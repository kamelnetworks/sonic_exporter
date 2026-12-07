package main

import (
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestReadExporterConfig(t *testing.T) {
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr(), DB: redisDBConfig})
	t.Cleanup(func() { _ = client.Close() })

	config, err := readExporterConfig(t.Context(), client)
	if err != nil {
		t.Fatalf("read default config: %v", err)
	}
	if config.Port != 9893 || config.VRF != "" {
		t.Fatalf("default config = %+v, want port 9893 and empty VRF", config)
	}

	mini.Select(redisDBConfig)
	mini.HSet("SONIC_EXPORTER|default", "port", "1234", "vrf", "mgmt")

	config, err = readExporterConfig(t.Context(), client)
	if err != nil {
		t.Fatalf("read updated config: %v", err)
	}
	if config.Port != 1234 || config.VRF != "mgmt" {
		t.Fatalf("updated config = %+v, want port 1234 and VRF mgmt", config)
	}

	mini.HSet("SONIC_EXPORTER|default", "port", "70000")
	if _, err := readExporterConfig(t.Context(), client); err == nil {
		t.Fatal("readExporterConfig accepted an out-of-range port")
	}
}

func TestListenForConfig(t *testing.T) {
	ln, err := listenForConfig(ExporterConfig{Port: 0})
	if err != nil {
		t.Fatalf("listenForConfig: %v", err)
	}
	defer ln.Close()
	if ln.Addr() == nil {
		t.Fatal("listener has no address")
	}
}
