package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The provider list is read from the YAML list and from a comma-separated
// environment variable; omitted, it is empty — every provider off.
func TestLoad_EnabledProviders(t *testing.T) {
	// xconfig also reads command-line flags; hide go test's own.
	args := os.Args
	os.Args = args[:1]
	t.Cleanup(func() { os.Args = args })

	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("absent means none", func(t *testing.T) {
		t.Setenv("DLBTEST_TELEGRAM_BOT_API_TOKEN", "x")
		conf, err := Load[Config]([]string{write("none.yaml", "log:\n  level: info\n")}, "DLBTEST")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(conf.EnabledProviders) != 0 {
			t.Errorf("providers = %v, want none", conf.EnabledProviders)
		}
	})

	t.Run("yaml list", func(t *testing.T) {
		t.Setenv("DLBTEST_TELEGRAM_BOT_API_TOKEN", "x")
		conf, err := Load[Config]([]string{write("list.yaml", "enabled_providers:\n  - instagram\n  - tiktok\n  - twitter\n")}, "DLBTEST")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if want := []string{"instagram", "tiktok", "twitter"}; !slices.Equal(conf.EnabledProviders, want) {
			t.Errorf("providers = %v, want %v", conf.EnabledProviders, want)
		}
	})

	t.Run("env comma list", func(t *testing.T) {
		t.Setenv("DLBTEST_TELEGRAM_BOT_API_TOKEN", "x")
		t.Setenv("DLBTEST_ENABLED_PROVIDERS", "instagram,twitter")
		conf, err := Load[Config]([]string{write("env.yaml", "log:\n  level: info\n")}, "DLBTEST")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if want := []string{"instagram", "twitter"}; !slices.Equal(conf.EnabledProviders, want) {
			t.Errorf("providers = %v, want %v", conf.EnabledProviders, want)
		}
	})
}

// The gRPC API is off unless enabled explicitly, although mx defaults it on.
func TestLoad_GrpcDisabledByDefault(t *testing.T) {
	args := os.Args
	os.Args = args[:1]
	t.Cleanup(func() { os.Args = args })

	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("default off", func(t *testing.T) {
		t.Setenv("DLBTEST_TELEGRAM_BOT_API_TOKEN", "x")
		conf, err := Load[Config]([]string{write("a.yaml", "log:\n  level: info\n")}, "DLBTEST")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if conf.Grpc.Enabled {
			t.Error("grpc enabled by default")
		}
		// The other defaults still match mx's.
		if tr := conf.Grpc.Transport(); tr.Enabled || tr.Addr != ":9000" || tr.Network != "tcp" {
			t.Errorf("transport config = %+v, want off on :9000/tcp", tr)
		}
	})

	t.Run("yaml false stays off", func(t *testing.T) {
		t.Setenv("DLBTEST_TELEGRAM_BOT_API_TOKEN", "x")
		conf, err := Load[Config]([]string{write("d.yaml", "grpc:\n  enabled: false\n")}, "DLBTEST")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if conf.Grpc.Enabled {
			t.Error("grpc.enabled: false in yaml ignored")
		}
	})

	t.Run("yaml turns it on", func(t *testing.T) {
		t.Setenv("DLBTEST_TELEGRAM_BOT_API_TOKEN", "x")
		conf, err := Load[Config]([]string{write("b.yaml", "grpc:\n  enabled: true\n")}, "DLBTEST")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !conf.Grpc.Enabled {
			t.Error("grpc.enabled: true ignored")
		}
	})

	t.Run("env turns it on", func(t *testing.T) {
		t.Setenv("DLBTEST_TELEGRAM_BOT_API_TOKEN", "x")
		t.Setenv("DLBTEST_GRPC_ENABLED", "true")
		conf, err := Load[Config]([]string{write("c.yaml", "log:\n  level: info\n")}, "DLBTEST")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !conf.Grpc.Enabled {
			t.Error("DLBTEST_GRPC_ENABLED=true ignored")
		}
	})
}
