package secrets

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
)

type fake map[string]string

func (f fake) BatchGetSecretValue(_ context.Context, in *secretsmanager.BatchGetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.BatchGetSecretValueOutput, error) {
	out := &secretsmanager.BatchGetSecretValueOutput{}
	for _, n := range in.SecretIdList {
		if s, ok := f[n]; ok {
			out.SecretValues = append(out.SecretValues, types.SecretValueEntry{Name: aws.String(n), SecretString: aws.String(s)})
		}
	}
	return out, nil
}

var names = []string{"staging/apps/orders-1", "staging/apps/orders-2"}

func TestLoadMerges(t *testing.T) {
	got, err := Load(context.Background(), fake{names[0]: `{"a":"1"}`, names[1]: `{"b":2}`}, names)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"a": "1", "b": float64(2)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestLoadRejects(t *testing.T) {
	cases := []struct {
		name string
		f    fake
		want string
	}{
		{"missing part", fake{names[0]: `{"a":"1"}`}, "missing"},
		{"not an object", fake{names[0]: `{"a":"1"}`, names[1]: `["b"]`}, "not a JSON object"},
		{"duplicate key", fake{names[0]: `{"a":"1"}`, names[1]: `{"a":"2"}`}, "in both"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(context.Background(), c.f, names)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// partial returns one value and an error for the other part, as Secrets
// Manager does for a part that has no value yet.
type partial struct{}

func (partial) BatchGetSecretValue(context.Context, *secretsmanager.BatchGetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.BatchGetSecretValueOutput, error) {
	return &secretsmanager.BatchGetSecretValueOutput{
		SecretValues: []types.SecretValueEntry{{Name: aws.String(names[0]), SecretString: aws.String(`{"a":"1"}`)}},
		Errors:       []types.APIErrorType{{SecretId: aws.String(names[1]), ErrorCode: aws.String("ResourceNotFoundException")}},
	}, nil
}

func TestLoadRejectsPartialErrors(t *testing.T) {
	_, err := Load(context.Background(), partial{}, names)
	if err == nil || !strings.Contains(err.Error(), names[1]) {
		t.Fatalf("err = %v, want an error naming %s", err, names[1])
	}
}
