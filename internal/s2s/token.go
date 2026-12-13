// Package s2s proves a caller's IAM role to another service with a presigned
// sts:GetCallerIdentity request that the callee sends to STS.
package s2s

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// Header carries the token on a call between services.
const Header = "X-Cell-Auth"

const (
	calleeHeader  = "X-Cell-Callee"
	maxExpirySecs = 60
)

// Presigner is satisfied by *sts.PresignClient.
type Presigner interface {
	PresignGetCallerIdentity(ctx context.Context, params *sts.GetCallerIdentityInput, optFns ...func(*sts.PresignOptions)) (*v4.PresignedHTTPRequest, error)
}

type token struct {
	URL     string      `json:"url"`
	Headers http.Header `json:"headers"`
}

// presign signs GetCallerIdentity for callee, with the callee's name as a
// signed header, valid for 60 seconds.
func presign(ctx context.Context, p Presigner, callee string) (string, error) {
	req, err := p.PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{}, func(o *sts.PresignOptions) {
		o.ClientOptions = append(o.ClientOptions, func(so *sts.Options) {
			so.APIOptions = append(so.APIOptions,
				smithyhttp.SetHeaderValue(calleeHeader, callee),
				smithyhttp.SetHeaderValue("X-Amz-Expires", strconv.Itoa(maxExpirySecs)),
			)
		})
	})
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(token{URL: req.URL, Headers: req.SignedHeader})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// TokenSource reuses a token per callee until 10 seconds before it expires,
// so a callee sends STS about one request a minute per caller.
type TokenSource struct {
	presigner Presigner

	mu     sync.Mutex
	tokens map[string]sourced
}

type sourced struct {
	token   string
	refresh time.Time
}

func NewTokenSource(p Presigner) *TokenSource {
	return &TokenSource{presigner: p, tokens: map[string]sourced{}}
}

func (s *TokenSource) Token(ctx context.Context, callee string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if t, ok := s.tokens[callee]; ok && now.Before(t.refresh) {
		return t.token, nil
	}
	tok, err := presign(ctx, s.presigner, callee)
	if err != nil {
		return "", err
	}
	s.tokens[callee] = sourced{token: tok, refresh: now.Add((maxExpirySecs - 10) * time.Second)}
	return tok, nil
}
