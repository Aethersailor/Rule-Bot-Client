package openwrt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestorePreservesDataOnFailure(t *testing.T) {
	imported := []byte("imported.example\n")
	source := newArchiveTestBackend(t, Source{ID: SourceOpenClash, Type: SourceOpenClash, Name: "OpenClash", Enabled: true}, imported)
	config := []byte("config openclash 'config'\n\toption cn_port '9090'\n")
	if err := os.WriteFile(rooted(source.Root, "/etc/config/openclash"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Dispatch(t.Context(), "generate", nil); err != nil {
		t.Fatal(err)
	}
	payload := backupRestorePayload(t, source)

	for _, tc := range []struct {
		name          string
		rows          int
		missingConfig bool
		wantErr       string
	}{
		{name: "rollback", rows: 120_000, wantErr: "no enabled controller"},
		{name: "oversized rollback backup", rows: 210_000, wantErr: "4 MiB"},
		{name: "rollback without previous UCI", rows: 2, missingConfig: true, wantErr: "no enabled controller"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var domains bytes.Buffer
			domains.Grow(tc.rows * 24)
			for i := range tc.rows {
				fmt.Fprintf(&domains, "host%07d-example.net\n", i)
			}
			b := newArchiveTestBackend(t, archiveTestManualSource(), domains.Bytes())
			configPath := rooted(b.Root, "/etc/config/rule_bot_client")
			originalConfig, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.missingConfig {
				if err := os.Remove(configPath); err != nil {
					t.Fatal(err)
				}
			}
			if tc.rows*24 > maxBackupBytes {
				if _, err := b.Dispatch(t.Context(), "backup", nil); err == nil || !strings.Contains(err.Error(), "4 MiB") {
					t.Errorf("backup error = %v, want size limit", err)
				}
			}
			_, err = b.Dispatch(t.Context(), "restore", payload)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("restore error = %v, want %q", err, tc.wantErr)
			}
			checkArchiveTestData(t, b, domains.Bytes())
			if tc.missingConfig {
				if _, err := os.Stat(configPath); !os.IsNotExist(err) {
					t.Errorf("UCI after rollback: stat error = %v, want file absent", err)
				}
			} else {
				checkArchiveTestFile(t, configPath, originalConfig)
			}
		})
	}
}

func TestBackupRestoreRoundTrip(t *testing.T) {
	domains := []byte("one.example\ntwo.example\n")
	source := newArchiveTestBackend(t, archiveTestManualSource(), domains)
	target := newArchiveTestBackend(t, archiveTestManualSource(), []byte("original.example\n"))
	configPath := rooted(target.Root, "/etc/config/rule_bot_client")
	if err := os.Remove(configPath); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Dispatch(t.Context(), "restore", backupRestorePayload(t, source)); err != nil {
		t.Fatal(err)
	}
	checkArchiveTestData(t, target, domains)
	sourceConfig, err := os.ReadFile(rooted(source.Root, "/etc/config/rule_bot_client"))
	if err != nil {
		t.Fatal(err)
	}
	checkArchiveTestFile(t, configPath, sourceConfig)
}

func archiveTestManualSource() Source {
	return Source{ID: "src_12345678", Type: SourceManual, Enabled: true, Name: "Manual", URL: "http://127.0.0.1:9090"}
}

func archiveTestFiles(domains []byte) map[string][]byte {
	pendingOffset := bytes.IndexByte(domains, '\n') + 1
	if pendingOffset == len(domains) {
		pendingOffset = 0
	}
	state := fmt.Appendf(nil, `{"version":2,"offset":%d,"pending":[{"offset":%d,"next_attempt":"2030-01-02T03:04:05Z","delay":2000000000}],"pause_until":"2030-01-02T03:04:05Z"}`+"\n", len(domains), pendingOffset)
	return map[string][]byte{
		"domains.txt":        domains,
		"rulebot-state.json": state,
	}
}

func newArchiveTestBackend(t *testing.T, source Source, domains []byte) Backend {
	t.Helper()
	b := Backend{Root: t.TempDir(), Testing: true}
	settings := DefaultSettings()
	settings.Sources = []Source{source}
	config := rooted(b.Root, "/etc/config/rule_bot_client")
	if err := os.MkdirAll(filepath.Dir(config), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, RenderUCI(settingsUCI(settings)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Dispatch(t.Context(), "initialize", nil); err != nil {
		t.Fatal(err)
	}
	for name, data := range archiveTestFiles(domains) {
		if err := os.WriteFile(rooted(b.Root, "/etc/rule-bot-client/data/"+name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func backupRestorePayload(t *testing.T, b Backend) []byte {
	t.Helper()
	result, err := b.Dispatch(t.Context(), "backup", nil)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"archive": result.(map[string]any)["archive"]})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func checkArchiveTestData(t *testing.T, b Backend, domains []byte) {
	t.Helper()
	for name, want := range archiveTestFiles(domains) {
		checkArchiveTestFile(t, rooted(b.Root, "/etc/rule-bot-client/data/"+name), want)
	}
}

func checkArchiveTestFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	} else if !bytes.Equal(got, want) {
		t.Errorf("%s contents differ (got %d bytes, want %d)", filepath.Base(path), len(got), len(want))
	}
}
