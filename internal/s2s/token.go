// Package s2s proves a caller's IAM role to another service with a presigned
// sts:GetCallerIdentity request that the callee sends to STS.
package s2s

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"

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

// Token presigns GetCallerIdentity for callee, with the callee's name as a
// signed header, valid for 60 seconds.
func Token(ctx context.Context, p Presigner, callee string) (string, error) {
	req, err := p.PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{}, func(o *sts.PresignOptions) {
		o.ClientOptions = append(o.ClientOptions, func(so *sts.Options) {
			so.APIOptions = append(so.APIOptions,
				smithyhttp.SetHeaderValue(calleeHeader, callee),
				smithyhttp.SetHeaderValue("X-Amz-Expires", "60"),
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
