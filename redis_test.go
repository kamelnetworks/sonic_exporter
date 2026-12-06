package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/sirupsen/logrus"
)

func TestReadRedisPassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "passwd")
	if err := os.WriteFile(path, []byte("  s3cret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	password, err := readRedisPassword(path)
	if err != nil {
		t.Fatalf("readRedisPassword: %v", err)
	}
	if password != "s3cret" {
		t.Fatalf("readRedisPassword = %q, want %q", password, "s3cret")
	}

	missing, err := readRedisPassword(filepath.Join(dir, "missing"))
	if err != nil {
		t.Fatalf("missing password file should not be an error: %v", err)
	}
	if missing != "" {
		t.Fatalf("missing password file returned %q, want empty", missing)
	}
}

func TestNewRedisClientWithPasswordFile(t *testing.T) {
	mini := miniredis.RunT(t)
	mini.RequireAuth("s3cret")

	path := filepath.Join(t.TempDir(), "passwd")
	if err := os.WriteFile(path, []byte("s3cret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	client, err := newRedisClient(redisClientConfig{
		Network:      "tcp",
		Addr:         mini.Addr(),
		PasswordFile: path,
		DB:           redisDBConfig,
	}, logrus.New())
	if err != nil {
		t.Fatalf("newRedisClient: %v", err)
	}
	defer client.Close()

	if err := client.Ping(t.Context()).Err(); err != nil {
		t.Fatalf("ping: %v", err)
	}
}

func TestNewRedisClientWithoutPasswordFile(t *testing.T) {
	mini := miniredis.RunT(t)

	client, err := newRedisClient(redisClientConfig{
		Network:      "tcp",
		Addr:         mini.Addr(),
		PasswordFile: filepath.Join(t.TempDir(), "missing"),
		DB:           redisDBState,
	}, logrus.New())
	if err != nil {
		t.Fatalf("newRedisClient: %v", err)
	}
	defer client.Close()

	if err := client.Ping(t.Context()).Err(); err != nil {
		t.Fatalf("ping: %v", err)
	}
}

func TestNewRedisClientRejectsWrongPassword(t *testing.T) {
	mini := miniredis.RunT(t)
	mini.RequireAuth("s3cret")

	path := filepath.Join(t.TempDir(), "passwd")
	if err := os.WriteFile(path, []byte("wrong\n"), 0600); err != nil {
		t.Fatal(err)
	}

	_, err := newRedisClient(redisClientConfig{
		Network:      "tcp",
		Addr:         mini.Addr(),
		PasswordFile: path,
		DB:           redisDBConfig,
	}, logrus.New())
	if err == nil {
		t.Fatal("newRedisClient succeeded with the wrong password")
	}
}
