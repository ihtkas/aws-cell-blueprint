package s2s

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// Identity is satisfied by *sts.Client.
type Identity interface {
	GetCallerIdentity(ctx context.Context, params *sts.GetCallerIdentityInput, optFns ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// Verifier checks tokens sent to the service it is named for.
type Verifier struct {
	name, env, account, stsHost string
	callers                     []string
	client                      *http.Client

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	caller  string
	expires time.Time
}

// NewVerifier reads the service's own account from STS. callers are the
// services allowed to call it.
func NewVerifier(ctx context.Context, id Identity, name, env, region string, callers []string) (*Verifier, error) {
	out, err := id.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, fmt.Errorf("own identity: %w", err)
	}
	if out.Account == nil || *out.Account == "" {
		return nil, errors.New("own identity has no account")
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		// Only the STS host checked in request may answer.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return newVerifier(name, env, *out.Account, region, callers, client), nil
}

func newVerifier(name, env, account, region string, callers []string, client *http.Client) *Verifier {
	return &Verifier{
		name: name, env: env, account: account,
		stsHost: "sts." + region + ".amazonaws.com",
		callers: callers, client: client,
		cache: map[string]cached{},
	}
}

// Verify returns the calling service's name.
func (v *Verifier) Verify(ctx context.Context, tok string) (string, error) {
	now := time.Now()
	v.mu.Lock()
	c, ok := v.cache[tok]
	v.mu.Unlock()
	if ok && now.Before(c.expires) {
		return c.caller, nil
	}

	req, expires, err := v.request(ctx, tok)
	if err != nil {
		return "", err
	}
	arn, err := v.send(req)
	if err != nil {
		return "", err
	}
	caller, err := v.callerFromARN(arn)
	if err != nil {
		return "", err
	}

	v.mu.Lock()
	for k, e := range v.cache {
		if !now.Before(e.expires) {
			delete(v.cache, k)
		}
	}
	v.cache[tok] = cached{caller: caller, expires: expires}
	v.mu.Unlock()
	return caller, nil
}

// request checks the token and builds the STS request it describes.
func (v *Verifier) request(ctx context.Context, tok string) (*http.Request, time.Time, error) {
	b, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("token encoding: %w", err)
	}
	var t token
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, time.Time{}, fmt.Errorf("token json: %w", err)
	}
	u, err := url.Parse(t.URL)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("token url: %w", err)
	}
	if u.Scheme != "https" || u.Host != v.stsHost || u.User != nil {
		return nil, time.Time{}, fmt.Errorf("token url is not https://%s", v.stsHost)
	}
	q := u.Query()
	if !slices.Equal(q["Action"], []string{"GetCallerIdentity"}) {
		return nil, time.Time{}, errors.New("token action is not GetCallerIdentity")
	}
	if len(q["X-Amz-Expires"]) != 1 {
		return nil, time.Time{}, errors.New("token needs one X-Amz-Expires")
	}
	secs, err := strconv.Atoi(q.Get("X-Amz-Expires"))
	if err != nil || secs <= 0 || secs > maxExpirySecs {
		return nil, time.Time{}, fmt.Errorf("token expiry %q is not 1 to %d seconds", q.Get("X-Amz-Expires"), maxExpirySecs)
	}
	signed, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("token date: %w", err)
	}
	if !slices.Contains(strings.Split(q.Get("X-Amz-SignedHeaders"), ";"), strings.ToLower(calleeHeader)) {
		return nil, time.Time{}, errors.New("token does not sign the callee")
	}
	callee := t.Headers.Get(calleeHeader)
	if callee != v.name {
		return nil, time.Time{}, fmt.Errorf("token is for %q, not %q", callee, v.name)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	req.Header.Set(calleeHeader, callee)
	// A token dated in the future must not stay cached past its lifetime.
	lifetime := time.Duration(secs) * time.Second
	expires := signed.Add(lifetime)
	if limit := time.Now().Add(lifetime); limit.Before(expires) {
		expires = limit
	}
	return req, expires, nil
}

func (v *Verifier) send(req *http.Request) (string, error) {
	resp, err := v.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("sts: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("sts body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("sts status %d: %s", resp.StatusCode, body)
	}
	var out struct {
		ARN string `xml:"GetCallerIdentityResult>Arn"`
	}
	if err := xml.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("sts xml: %w", err)
	}
	return out.ARN, nil
}

// callerFromARN accepts arn:aws:sts::<account>:assumed-role/<env>-<caller>-task/<session>.
func (v *Verifier) callerFromARN(arn string) (string, error) {
	rest, ok := strings.CutPrefix(arn, "arn:aws:sts::"+v.account+":assumed-role/")
	if !ok {
		return "", fmt.Errorf("caller %q is not an assumed role in account %s", arn, v.account)
	}
	role, session, ok := strings.Cut(rest, "/")
	if !ok || session == "" {
		return "", fmt.Errorf("caller %q has no session", arn)
	}
	for _, c := range v.callers {
		if role == v.env+"-"+c+"-task" {
			return c, nil
		}
	}
	return "", fmt.Errorf("caller role %q is not allowed", role)
}

// Middleware answers 401 without a token and 403 when it fails to verify.
func (v *Verifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get(Header)
		if tok == "" {
			http.Error(w, "missing "+Header, http.StatusUnauthorized)
			return
		}
		if _, err := v.Verify(r.Context(), tok); err != nil {
			slog.WarnContext(r.Context(), "s2s rejected", "error", err)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
