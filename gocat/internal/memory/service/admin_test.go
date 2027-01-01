package service

import (
	"errors"
	"testing"
	"time"
)

func TestAdminExpiration(t *testing.T) {
	s, _, _ := newTestService(t)
	token, _, err := s.SetAdmin("ses", true)
	if err != nil {
		t.Fatal(err)
	}
	g := s.adminGrants["ses"]
	g.until = time.Now().Add(-time.Second)
	s.adminGrants["ses"] = g
	if _, err := s.Admin(t.Context(), "ses", "msg", token, AdminInput{Action: "apply"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expired edit: %v", err)
	}
}
