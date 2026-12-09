package secrets

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func testBox(t *testing.T, fill byte) *Box {
	t.Helper()
	box, err := New(base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(fill), 32))))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestSealsAndBinds(t *testing.T) {
	t.Parallel()
	box := testBox(t, 'a')
	sealed := box.Seal("sk-ant-secret", "llm_keys:user:1")
	if strings.Contains(string(sealed), "sk-ant-secret") {
		t.Fatal("sealed value holds the plaintext")
	}
	opened, err := box.Open(sealed, "llm_keys:user:1")
	if err != nil || opened != "sk-ant-secret" {
		t.Fatalf("expected the secret back, got %q, %v", opened, err)
	}
	if string(sealed) == string(box.Seal("sk-ant-secret", "llm_keys:user:1")) {
		t.Error("expected a fresh nonce every time")
	}

	tampered := append([]byte{}, sealed...)
	tampered[len(tampered)-1] ^= 1
	refused := []struct {
		name    string
		box     *Box
		sealed  []byte
		binding string
	}{
		{name: "other binding", box: box, sealed: sealed, binding: "llm_keys:user:2"},
		{name: "other key", box: testBox(t, 'b'), sealed: sealed, binding: "llm_keys:user:1"},
		{name: "tampered", box: box, sealed: tampered, binding: "llm_keys:user:1"},
		{name: "truncated", box: box, sealed: sealed[:5], binding: "llm_keys:user:1"},
	}
	for _, test := range refused {
		if _, err := test.box.Open(test.sealed, test.binding); !errors.Is(err, ErrOpen) {
			t.Errorf("%s: expected ErrOpen, got %v", test.name, err)
		}
	}
}

func TestRefusesBadKeys(t *testing.T) {
	t.Parallel()
	if _, err := New("not base64!"); err == nil {
		t.Error("expected an error for a key that isn't base64")
	}
	if _, err := New(base64.StdEncoding.EncodeToString([]byte("too short"))); err == nil {
		t.Error("expected an error for a key that isn't 32 bytes")
	}
}
