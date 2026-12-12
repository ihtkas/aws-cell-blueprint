package main

import (
	"strings"
	"testing"
)

func TestServiceNames(t *testing.T) {
	if err := validateService("order-history"); err != nil {
		t.Error(err)
	}
	if got := dbName("order-history"); got != "order_history" {
		t.Errorf("dbName = %q", got)
	}
	for _, bad := range []string{"", "Orders", "1orders", "orders_v2", "orders;drop", strings.Repeat("a", maxServiceLen+1)} {
		if validateService(bad) == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestDecide(t *testing.T) {
	for _, tc := range []struct {
		roleExists, hasValue bool
		want                 action
	}{
		{false, false, create},
		{false, true, create},
		{true, false, reset},
		{true, true, skip},
	} {
		if got := decide(tc.roleExists, tc.hasValue); got != tc.want {
			t.Errorf("decide(%v, %v) = %s, want %s", tc.roleExists, tc.hasValue, got, tc.want)
		}
	}
}
