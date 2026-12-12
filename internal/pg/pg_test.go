package pg

import (
	"strings"
	"testing"
)

func TestConfigFromSecretRequiresEveryField(t *testing.T) {
	_, err := ConfigFromSecret(`{"engine":"postgres","host":"db","port":5432,"username":"u","password":"p"}`)
	if err == nil || !strings.Contains(err.Error(), "missing dbname") {
		t.Fatalf("err = %v, want missing dbname", err)
	}
}
