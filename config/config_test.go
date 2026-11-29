package config

import (
	"context"
	"strings"
	"testing"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/tool"
)

func TestConfigDefaultAndSensitiveMasking(t *testing.T) {
	ctx := context.Background()
	handler := &ConfigHandler{}
	yamlText := handler.GetDefault(ctx)

	cfg, err := parseConfig(ctx, yamlText)
	if err != nil {
		t.Fatalf("parseConfig default failed: %+v", err)
	}
	if cfg.WriteUser.Username != "admin" {
		t.Fatalf("unexpected default username: got=%q want=%q", cfg.WriteUser.Username, "admin")
	}
	if !tool.IsValidPasswordHash(cfg.WriteUser.PasswordHash) {
		t.Fatalf("default password hash invalid: %q", cfg.WriteUser.PasswordHash)
	}
	if len(cfg.ReadUsers) != 1 || cfg.ReadUsers[0].Username != "guest" {
		t.Fatalf("expected 1 default read user guest, got=%+v", cfg.ReadUsers)
	}
	if !tool.IsValidPasswordHash(cfg.ReadUsers[0].PasswordHash) {
		t.Fatalf("default read user password hash invalid: %q", cfg.ReadUsers[0].PasswordHash)
	}
	if cfg.ReadUsers[0].PasswordHash == cfg.WriteUser.PasswordHash {
		t.Fatalf("default read user password hash should be independently generated")
	}

	rendered := cfg.String()
	if strings.Contains(rendered, cfg.WriteUser.PasswordHash) ||
		strings.Contains(rendered, cfg.ReadUsers[0].PasswordHash) ||
		strings.Contains(rendered, cfg.WriteUser.ApiKey) ||
		strings.Contains(rendered, cfg.JwtSecret) {
		t.Fatalf("sensitive fields must not appear in Config.String(): %s", rendered)
	}
}

func TestConfigDuplicateUsernameRejected(t *testing.T) {
	ctx := context.Background()
	hash, err := tool.HashPassword(ctx, "TestPass1234")
	if err != nil {
		t.Fatalf("HashPassword failed: %+v", err)
	}
	raw := `
write_user:
  username: admin
  password_hash: "` + hash + `"
  api_key: "secret-api-key"
read_users:
  - username: admin
    password_hash: "` + hash + `"
jwt_secret: "secret-jwt-key"
`
	if _, err := parseConfig(ctx, raw); err == nil {
		t.Fatalf("expected error for duplicate username")
	}
	var claims model.Claims
	claims.PasswordDigest = "sensitive-digest"
	if strings.Contains(claims.String(), "sensitive-digest") {
		t.Fatalf("Claims.String() must mask PasswordDigest")
	}
}
