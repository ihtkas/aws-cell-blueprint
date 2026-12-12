// Package secrets loads a service's app secret parts and merges them.
package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// BatchGetSecretValue returns at most 20 secrets per page.
const maxParts = 20

// Client is satisfied by *secretsmanager.Client.
type Client interface {
	BatchGetSecretValue(ctx context.Context, params *secretsmanager.BatchGetSecretValueInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.BatchGetSecretValueOutput, error)
}

// Load fetches the named parts in one call and merges their JSON objects.
// A key may appear in only one part.
func Load(ctx context.Context, client Client, names []string) (map[string]any, error) {
	if len(names) == 0 || len(names) > maxParts {
		return nil, fmt.Errorf("need 1 to %d secret parts, got %d", maxParts, len(names))
	}
	out, err := client.BatchGetSecretValue(ctx, &secretsmanager.BatchGetSecretValueInput{SecretIdList: names})
	if err != nil {
		return nil, fmt.Errorf("get secret parts: %w", err)
	}
	if len(out.Errors) > 0 {
		var errs []error
		for _, e := range out.Errors {
			errs = append(errs, fmt.Errorf("secret %s: %s: %s", aws.ToString(e.SecretId), aws.ToString(e.ErrorCode), aws.ToString(e.Message)))
		}
		return nil, errors.Join(errs...)
	}
	values := map[string]string{}
	for _, v := range out.SecretValues {
		values[aws.ToString(v.Name)] = aws.ToString(v.SecretString)
	}

	merged := map[string]any{}
	from := map[string]string{}
	for _, name := range names {
		s, ok := values[name]
		if !ok {
			return nil, fmt.Errorf("secret %s: missing from the result", name)
		}
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			return nil, fmt.Errorf("secret %s: %w", name, err)
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("secret %s: not a JSON object", name)
		}
		for k, val := range obj {
			if prev, ok := from[k]; ok {
				return nil, fmt.Errorf("key %q is in both %s and %s", k, prev, name)
			}
			from[k] = name
			merged[k] = val
		}
	}
	return merged, nil
}
