package ds

import (
	"strings"
	"testing"
)

func TestSignalNamespaceEscapesBase64URLPunctuation(t *testing.T) {
	t.Parallel()
	namespace := SignalNamespace("_collection_fbffffff-ffff-ffff-ffff-ffffffffffff")

	if strings.Contains(namespace, "-") {
		t.Fatalf("namespace contains an unsafe hyphen: %q", namespace)
	}
	if !strings.Contains(namespace, "_h") {
		t.Fatalf("namespace did not escape a base64url hyphen: %q", namespace)
	}
	if !strings.Contains(namespace, "_u") {
		t.Fatalf("namespace did not escape a base64url underscore: %q", namespace)
	}
}

func TestSafeNamespace(t *testing.T) {
	t.Parallel()
	if got := SafeNamespace("a-b", "c d"); got != "_ab_c_d_" {
		t.Fatalf("SafeNamespace = %q", got)
	}
}
