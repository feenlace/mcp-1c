package main

import (
	"testing"

	"github.com/feenlace/mcp-1c/internal/config"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/onec"
)

func TestSelectedProfileCredentialPrecedence(t *testing.T) {
	saved := profile.Connection{Base: "http://example.test/1c", User: "stored", Password: "stored-test"}
	cases := []struct {
		name, base, user, password string
		wantUser, wantPassword     string
	}{
		{name: "saved", wantUser: "stored", wantPassword: "stored-test"},
		{name: "same publication", base: "http://EXAMPLE.test:80/1c/", wantUser: "stored", wantPassword: "stored-test"},
		{name: "other host", base: "http://other.example.test/1c"},
		{name: "same host other path", base: "http://example.test/1c-archive"},
		{name: "other user", user: "reader", wantUser: "reader"},
		{name: "explicit password", password: "new-test", wantUser: "stored", wantPassword: "new-test"},
		{name: "explicit pair", base: "http://other.example.test/1c", user: "new", password: "new-test", wantUser: "new", wantPassword: "new-test"},
		{name: "explicit userinfo", base: "http://named:synthetic@example.test/1c/", wantUser: "named", wantPassword: "synthetic"},
		{name: "explicit Unicode publication", base: "http://named:synthetic@example.test:80/Регион/%40архив/", wantUser: "named", wantPassword: "synthetic"},
		{name: "explicit user overrides userinfo", base: "http://named:synthetic@example.test/1c", user: "new", wantUser: "new"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{BaseURL: tc.base, User: tc.user, Password: tc.password}
			if err := applySelectedProfile(cfg, saved, tc.base != ""); err != nil {
				t.Fatal(err)
			}
			client := onec.NewClient(cfg.BaseURL, cfg.User, cfg.Password, onec.WithPublicationScope())
			if client.User != tc.wantUser || client.Password != tc.wantPassword {
				t.Fatal("the resulting credentials do not match the selected publication")
			}
		})
	}
}
