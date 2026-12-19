package app

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// a hash verifies its own password and no other, is salted, and refuses hashes it can't read
func TestPasswordHash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hash, err := HashPassword(ctx, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=1,p=4$") {
		t.Fatalf("want argon2id in PHC form, got %s", hash)
	}
	for password, want := range map[string]bool{
		"correct horse battery staple":  true,
		"correct horse battery staple ": false,
		"Correct horse battery staple":  false,
		"":                              false,
	} {
		if ok, err := VerifyPassword(ctx, password, hash); err != nil || ok != want {
			t.Fatalf("%q: want %v, got %v (%v)", password, want, ok, err)
		}
	}

	again, err := HashPassword(ctx, "correct horse battery staple")
	if err != nil || again == hash {
		t.Fatalf("want a fresh salt each hash, got %s twice (%v)", hash, err)
	}

	// a hash made with other parameters still verifies: they're read from it
	cheap := "$argon2id$v=19$m=8,t=1,p=1$c2FsdHNhbHQ$" + strings.Split(hash, "$")[5]
	if ok, err := VerifyPassword(ctx, "x", cheap); err != nil || ok {
		t.Fatalf("want a wrong key refused, got %v (%v)", ok, err)
	}

	for _, malformed := range []string{"", "plain", "$argon2i$v=19$m=65536,t=1,p=4$c2FsdA$a2V5", "$argon2id$v=16$m=65536,t=1,p=4$c2FsdA$a2V5",
		"$argon2id$v=19$m=65536,t=0,p=4$c2FsdA$a2V5", "$argon2id$v=19$m=65536,t=1,p=4$!!$a2V5", "$argon2id$v=19$m=65536,t=1,p=4$c2FsdA$"} {
		if ok, err := VerifyPassword(ctx, "x", malformed); err == nil || ok {
			t.Fatalf("%q: want an error, got %v (%v)", malformed, ok, err)
		}
	}

	if ok, err := VerifyPassword(ctx, "x", dummyHash()); err != nil || ok {
		t.Fatalf("want the dummy hash to verify nothing, got %v (%v)", ok, err)
	}
}

// hashing waits for a free slot, and gives up when its request does; not parallel, as it holds every slot meanwhile
func TestPasswordSlots(t *testing.T) {
	for range cap(argon2Slots) {
		argon2Slots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		_, err := HashPassword(ctx, "correct horse battery staple")
		done <- err
	}()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("want a hash waiting for a slot to give up with its request, got %v", err)
	}
	// the dummy hash needs no slot, so busy slots can't break it
	if hash := dummyHash(); !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("want the dummy hash while every slot is busy, got %q", hash)
	}
	go func() {
		_, err := HashPassword(context.Background(), "correct horse battery staple")
		done <- err
	}()
	<-argon2Slots
	if err := <-done; err != nil {
		t.Fatalf("want a hash to run once a slot frees, got %v", err)
	}
	for range cap(argon2Slots) - 1 {
		<-argon2Slots
	}
}
