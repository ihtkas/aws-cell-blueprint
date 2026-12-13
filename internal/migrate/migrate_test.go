package migrate

import (
	"slices"
	"testing"
)

func TestPendingSkipsAppliedInNameOrder(t *testing.T) {
	got := pending([]string{"003_c.sql", "001_a.sql", "002_b.sql"}, map[string]bool{"002_b.sql": true})
	if want := []string{"001_a.sql", "003_c.sql"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
