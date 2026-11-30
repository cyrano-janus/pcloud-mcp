package config

import (
	"github.com/cyrano-janus/pcloud-mcp/internal/credential"
	"strings"
	"testing"
)

func TestVideoFlag(t *testing.T) {
	for _, value := range []string{"true", "false", "", "yes"} {
		cfg, err := Load(func(k string) (string, bool) {
			if k == "PCLOUD_ENABLE_VIDEO" {
				return value, true
			}
			switch k {
			case "PCLOUD_ACCESS_TOKEN":
				return "fixture", true
			case "PCLOUD_REGION":
				return "eu", true
			case "PCLOUD_USER_ID":
				return "7", true
			case "PCLOUD_ROOT_FOLDER_ID":
				return "10", true
			}
			return "", false
		})
		if value == "true" || value == "false" {
			if err != nil || cfg.EnableVideo != (value == "true") {
				t.Fatal("flag incorrect")
			}
		} else if err == nil {
			t.Fatal("invalid flag accepted")
		}
	}
}
func TestDedupDeleteFlag(t *testing.T) {
	values := map[string]string{"PCLOUD_ACCESS_TOKEN": "fixture", "PCLOUD_REGION": "eu", "PCLOUD_USER_ID": "7", "PCLOUD_ROOT_FOLDER_ID": "10", "PCLOUD_ENABLE_DEDUP_DELETE": "true"}
	load := func() (Config, error) {
		return Load(func(k string) (string, bool) { v, ok := values[k]; return v, ok })
	}
	cfg, err := load()
	if err != nil || !cfg.EnableDedupDelete || cfg.EnableWrites {
		t.Fatal("dedup flag did not stay isolated", err)
	}
	values["PCLOUD_ENABLE_DEDUP_DELETE"] = "yes"
	if _, err := load(); err == nil {
		t.Fatal("invalid dedup flag accepted")
	}
}

func TestRuntimeConfig(t *testing.T) {
	base := map[string]string{"PCLOUD_ACCESS_TOKEN": "test-value", "PCLOUD_REGION": "eu", "PCLOUD_USER_ID": "7", "PCLOUD_ROOT_FOLDER_ID": "10"}
	for _, key := range []string{"PCLOUD_REGION", "PCLOUD_USER_ID", "PCLOUD_ROOT_FOLDER_ID"} {
		_, err := Load(func(k string) (string, bool) {
			if k == key {
				return "", false
			}
			v, ok := base[k]
			return v, ok
		})
		if err == nil {
			t.Fatalf("missing %s accepted", key)
		}
	}
	cfg, err := Load(func(k string) (string, bool) { v, ok := base[k]; return v, ok })
	if err != nil || cfg.EnableWrites || cfg.RootFolderID != 10 {
		t.Fatal("defaults invalid", err)
	}
	base["PCLOUD_MCP_TRANSPORT"] = "http"
	if _, err := Load(func(k string) (string, bool) { v, ok := base[k]; return v, ok }); err == nil {
		t.Fatal("unprotected HTTP accepted")
	}
}

func TestRenderProxyRequiresExplicitRuntime(t *testing.T) {
	values := map[string]string{"PCLOUD_MCP_TLS_PROXY": "render", "RENDER": "true", "PORT": "10000", "RENDER_EXTERNAL_URL": "https://pcloud-mcp.onrender.com"}
	load := func() (Config, error) {
		return Load(func(k string) (string, bool) { v, ok := values[k]; return v, ok })
	}
	cfg, err := load()
	if err != nil || !cfg.RenderProxy || cfg.Listen != "0.0.0.0:10000" || cfg.PublicURL != "https://pcloud-mcp.onrender.com/mcp" {
		t.Fatal("invalid Render config", err)
	}
	for _, key := range []string{"RENDER", "PORT"} {
		saved := values[key]
		delete(values, key)
		if _, err := load(); err == nil {
			t.Fatalf("missing %s accepted", key)
		}
		values[key] = saved
	}
	values["PCLOUD_MCP_TLS_PROXY"] = "arbitrary"
	if _, err := load(); err == nil {
		t.Fatal("unknown proxy accepted")
	}
}

func TestEncryptedCredentialOwnerBinding(t *testing.T) {
	key := strings.Repeat("ab", 32)
	encrypted, err := credential.Seal(key, credential.Data{Token: "secret", Region: "eu", UserID: 7})
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"PCLOUD_CREDENTIAL_ENVELOPE": encrypted, "PCLOUD_TOKEN_ENCRYPTION_KEY": key, "PCLOUD_REGION": "eu", "PCLOUD_USER_ID": "7", "PCLOUD_ROOT_FOLDER_ID": "10"}
	load := func() (Config, error) {
		return Load(func(k string) (string, bool) { v, ok := values[k]; return v, ok })
	}
	cfg, err := load()
	if err != nil || cfg.AccessToken != "secret" {
		t.Fatal("encrypted config failed", err)
	}
	for _, item := range []struct{ key, value string }{{"PCLOUD_USER_ID", "8"}, {"PCLOUD_REGION", "us"}, {"PCLOUD_TOKEN_ENCRYPTION_KEY", strings.Repeat("cd", 32)}, {"PCLOUD_ACCESS_TOKEN", "other"}} {
		saved, ok := values[item.key]
		values[item.key] = item.value
		if _, err := load(); err == nil {
			t.Fatal("credential binding bypassed", item.key)
		}
		if ok {
			values[item.key] = saved
		} else {
			delete(values, item.key)
		}
	}
}
