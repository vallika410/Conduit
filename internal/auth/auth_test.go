package auth

import (
	"testing"
	"time"
)

func TestJWTRoundTrip(t *testing.T) {
	m := NewManager("test-secret", time.Hour)
	tok, err := m.Issue("user-123", "a@example.com")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	claims, err := m.Verify(tok)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if claims.UserID != "user-123" {
		t.Errorf("UserID = %q, want user-123", claims.UserID)
	}
	if claims.Email != "a@example.com" {
		t.Errorf("Email = %q, want a@example.com", claims.Email)
	}
}

func TestJWTRejectsBadSecret(t *testing.T) {
	issuer := NewManager("secret-a", time.Hour)
	verifier := NewManager("secret-b", time.Hour)
	tok, err := issuer.Issue("u", "e@example.com")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := verifier.Verify(tok); err == nil {
		t.Fatal("expected verification to fail with wrong secret")
	}
}

func TestJWTRejectsExpired(t *testing.T) {
	m := NewManager("secret", -time.Minute) // already expired
	tok, err := m.Issue("u", "e@example.com")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := m.Verify(tok); err == nil {
		t.Fatal("expected expired token to be rejected")
	}
}
