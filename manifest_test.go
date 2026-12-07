package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestManifestIsValidFor202611PackageManager(t *testing.T) {
	data, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Version string `json:"version"`
		Package struct {
			Version string `json:"version"`
			Name    string `json:"name"`
		} `json:"package"`
		Service struct {
			Name        string   `json:"name"`
			Requires    []string `json:"requires"`
			After       []string `json:"after"`
			HostService bool     `json:"host-service"`
		} `json:"service"`
		Container struct {
			Privileged bool     `json:"privileged"`
			Volumes    []string `json:"volumes"`
		} `json:"container"`
		CLI struct {
			Config []string `json:"config"`
		} `json:"cli"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("manifest.json is not valid JSON: %v", err)
	}

	if manifest.Version == "" {
		t.Error("manifest schema version is missing")
	}
	if manifest.Package.Version != "__VERSION__" {
		t.Errorf("package version = %q, want __VERSION__ placeholder", manifest.Package.Version)
	}
	if manifest.Package.Name != "sonic_exporter" || manifest.Service.Name != "sonic_exporter" {
		t.Errorf("unexpected package/service name: %q/%q", manifest.Package.Name, manifest.Service.Name)
	}
	if !manifest.Service.HostService {
		t.Error("sonic_exporter must be a host service")
	}
	if len(manifest.Service.Requires) == 0 || len(manifest.Service.After) == 0 {
		t.Error("service must require and start after the database service")
	}
	if manifest.Container.Privileged {
		t.Error("container must not be privileged")
	}
	if len(manifest.Container.Volumes) == 0 {
		t.Error("container volumes are missing")
	}
	for _, volume := range manifest.Container.Volumes {
		if strings.Contains(volume, "dbus") || strings.Contains(volume, "/sys") {
			t.Errorf("container volume %q grants unnecessary host access", volume)
		}
	}
	if len(manifest.CLI.Config) != 1 || manifest.CLI.Config[0] != "/cli/config.py" {
		t.Errorf("CLI config plugin = %v, want [/cli/config.py]", manifest.CLI.Config)
	}
}
