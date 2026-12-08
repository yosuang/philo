package auth

import "testing"

func TestParseAndAuthenticate(t *testing.T) {
	creds, err := ParseCredentials("one|actor-a|owner-a, two|actor-b|owner-b")
	if err != nil {
		t.Fatal(err)
	}
	authn := New(creds)
	got, err := authn.Authenticate("Bearer one")
	if err != nil || got.ActorID != "actor-a" || got.OwnerID != "owner-a" {
		t.Fatalf("principal = %+v err=%v", got, err)
	}
	gotB, err := authn.Authenticate("bearer two")
	if err != nil || gotB.ActorID != "actor-b" || gotB.OwnerID != "owner-b" {
		t.Fatalf("principal = %+v err=%v", gotB, err)
	}
	for _, bad := range []string{
		"",
		"Bearer",
		"Bearer ",
		"Bearer missing",
		"Bearer one extra",
		"Bearer  one",
		"Bearer one\ttwo",
		"Basic one",
	} {
		if _, err := authn.Authenticate(bad); err == nil {
			t.Fatalf("bad header %q was accepted", bad)
		}
	}
}

func TestEmptyCredentialsAcceptNobody(t *testing.T) {
	creds, err := ParseCredentials("  ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(creds).Authenticate("Bearer one"); err == nil {
		t.Fatal("unconfigured authenticator accepted a token")
	}
}

func TestMalformedAndWhitespaceCredentialsRejected(t *testing.T) {
	for _, bad := range []string{
		"only-a-token",
		"tok space|actor|owner",
		"tok|actor space|owner",
		"tok|actor|owner\ttab",
		"|actor|owner",
		" , ",
	} {
		if _, err := ParseCredentials(bad); err == nil {
			t.Fatalf("malformed credentials %q were accepted", bad)
		}
	}
}
