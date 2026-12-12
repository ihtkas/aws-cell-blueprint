package pg

import (
	"strings"
	"testing"
)

func TestConfigFromSecretRejects(t *testing.T) {
	cases := []struct{ name, secret, want string }{
		{"missing field", `{"engine":"postgres","host":"db","port":5432,"username":"u","password":"p"}`, "missing dbname"},
		{"other engine", `{"engine":"mysql","host":"db","port":5432,"username":"u","password":"p","dbname":"d"}`, "not postgres"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ConfigFromSecret(c.secret)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}
