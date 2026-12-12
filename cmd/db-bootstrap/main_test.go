package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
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

// TestScramVerifier checks the verifier against the RFC 7677 example
// exchange: its keys must reproduce the client proof and server signature.
func TestScramVerifier(t *testing.T) {
	decode := func(s string) []byte {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	v, err := scramVerifier("pencil", decode("W22ZaJ0SNY7soEsUEjb6gQ=="))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`^SCRAM-SHA-256\$4096:W22ZaJ0SNY7soEsUEjb6gQ==\$([^:]+):(.+)$`).FindStringSubmatch(v)
	if m == nil {
		t.Fatalf("verifier %q", v)
	}
	storedKey, serverKey := decode(m[1]), decode(m[2])

	const authMessage = "n=user,r=rOprNGfwEbeRWgbNEkqO," +
		"r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096," +
		"c=biws,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0"
	if !bytes.Equal(hmacSHA256(serverKey, authMessage), decode("6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=")) {
		t.Error("server key does not reproduce the server signature")
	}
	proof := decode("dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ=")
	clientSig := hmacSHA256(storedKey, authMessage)
	clientKey := make([]byte, len(proof))
	for i := range proof {
		clientKey[i] = proof[i] ^ clientSig[i]
	}
	if sum := sha256.Sum256(clientKey); !bytes.Equal(sum[:], storedKey) {
		t.Error("stored key does not match the client proof")
	}
}
