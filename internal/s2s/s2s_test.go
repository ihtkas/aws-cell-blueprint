package s2s

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const (
	region  = "ap-southeast-1"
	account = "111111111111"
)

// redirect sends every request to the stand-in, whatever its host.
type redirect struct {
	to   *url.URL
	next http.RoundTripper
}

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Host = r.to.Host
	return r.next.RoundTrip(req)
}

// standIn answers GetCallerIdentity with arn when the callee header was sent.
func standIn(t *testing.T, arn string) *http.Client {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("Action") != "GetCallerIdentity" || r.Header.Get(calleeHeader) == "" {
			http.Error(w, "bad request", http.StatusForbidden)
			return
		}
		fmt.Fprintf(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Arn>%s</Arn><Account>%s</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`, arn, account)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: redirect{to: u, next: srv.Client().Transport}}
}

func newToken(t *testing.T, callee string) string {
	t.Helper()
	c := sts.New(sts.Options{
		Region:      region,
		Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider("AKID", "SECRET", "SESSION")),
	})
	tok, err := presign(context.Background(), sts.NewPresignClient(c), callee)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// edit decodes tok, applies f and encodes it again.
func edit(t *testing.T, tok string, f func(u *url.URL, q url.Values)) string {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		t.Fatal(err)
	}
	var tk token
	if err := json.Unmarshal(b, &tk); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(tk.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	f(u, q)
	u.RawQuery = q.Encode()
	tk.URL = u.String()
	b, err = json.Marshal(tk)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

const billingARN = "arn:aws:sts::" + account + ":assumed-role/staging-billing-task/abc123"

func TestVerifyAccepts(t *testing.T) {
	v := newVerifier("orders", "staging", account, region, []string{"billing"}, standIn(t, billingARN))
	caller, err := v.Verify(context.Background(), newToken(t, "orders"))
	if err != nil {
		t.Fatal(err)
	}
	if caller != "billing" {
		t.Fatalf("caller = %q", caller)
	}
}

func TestVerifyRejects(t *testing.T) {
	orders := newToken(t, "orders")
	cases := []struct {
		name string
		tok  string
		arn  string
	}{
		{"wrong host", edit(t, orders, func(u *url.URL, _ url.Values) { u.Host = "sts.amazonaws.com" }), billingARN},
		{"expiry too long", edit(t, orders, func(_ *url.URL, q url.Values) { q.Set("X-Amz-Expires", "900") }), billingARN},
		{"callee not signed", edit(t, orders, func(_ *url.URL, q url.Values) { q.Set("X-Amz-SignedHeaders", "host") }), billingARN},
		{"token for another callee", newToken(t, "billing"), billingARN},
		{"caller not allowed", orders, "arn:aws:sts::" + account + ":assumed-role/staging-other-task/abc123"},
		{"wrong account", orders, "arn:aws:sts::222222222222:assumed-role/staging-billing-task/abc123"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := newVerifier("orders", "staging", account, region, []string{"billing"}, standIn(t, c.arn))
			if caller, err := v.Verify(context.Background(), c.tok); err == nil {
				t.Fatalf("accepted as %q", caller)
			} else if strings.Contains(err.Error(), "sts status") {
				t.Fatalf("rejected by the stand-in, not the verifier: %v", err)
			}
		})
	}
}

type countingPresigner struct{ calls int }

func (p *countingPresigner) PresignGetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	p.calls++
	return &v4.PresignedHTTPRequest{URL: fmt.Sprintf("https://sts/%d", p.calls)}, nil
}

func TestTokenSourceReusesPerCallee(t *testing.T) {
	p := &countingPresigner{}
	s := NewTokenSource(p)
	for _, callee := range []string{"orders", "orders", "payments"} {
		if _, err := s.Token(context.Background(), callee); err != nil {
			t.Fatal(err)
		}
	}
	if p.calls != 2 {
		t.Fatalf("presigned %d times, want 2", p.calls)
	}
}
