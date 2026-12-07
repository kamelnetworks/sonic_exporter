package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/sirupsen/logrus"
)

const (
	// Database container socket exposed by SONiC 2026xx. The database instance
	// directory is bind-mounted into extension containers by the package
	// manager-generated container script as /var/run/redis.
	defaultRedisSocket = "/var/run/redis/redis.sock"
	// Password file used by SONiC deployments that enable Redis AUTH.
	defaultRedisPasswordFile = "/var/run/redis/auth/passwd"

	redisDBConfig   = 4
	redisDBCounters = 2
	redisDBState    = 6
)

type redisClientConfig struct {
	Network      string
	Addr         string
	PasswordFile string
	DB           int
	DialTimeout  time.Duration
}

func defaultRedisClientConfig(db int) redisClientConfig {
	network := "unix"
	addr := os.Getenv("SONIC_REDIS_SOCKET")
	if addr == "" {
		addr = defaultRedisSocket
	}
	passwordFile := os.Getenv("SONIC_REDIS_PASSWORD_FILE")
	if passwordFile == "" {
		passwordFile = defaultRedisPasswordFile
	}
	return redisClientConfig{
		Network:      network,
		Addr:         addr,
		PasswordFile: passwordFile,
		DB:           db,
		DialTimeout:  3 * time.Second,
	}
}

// readRedisPassword returns the password stored in path. A missing file means
// that this deployment does not use Redis AUTH, which is not an error.
func readRedisPassword(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	password, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(password)), nil
}

func redisOptions(cfg redisClientConfig, password string) *redis.Options {
	network := cfg.Network
	if network == "" {
		network = "unix"
	}
	timeout := cfg.DialTimeout
	if timeout == 0 {
		timeout = 3 * time.Second
	}
	return &redis.Options{
		Network:      network,
		Addr:         cfg.Addr,
		Password:     password,
		DB:           cfg.DB,
		DialTimeout:  timeout,
		ReadTimeout:  timeout,
		WriteTimeout: timeout,
	}
}

// newRedisClient connects to Redis using SONiC's unix socket and, when
// available, the password from /var/run/redis/auth/passwd. If AUTH with that
// password fails it retries without a password, which keeps the exporter
// working on older images and on images that have an empty auth file.
func newRedisClient(cfg redisClientConfig, log *logrus.Logger) (*redis.Client, error) {
	password, err := readRedisPassword(cfg.PasswordFile)
	if err != nil {
		// Do not include file contents in the log; only the path and error.
		log.WithError(err).Warnf("Unable to read Redis password file %s, trying without a password", cfg.PasswordFile)
		password = ""
	}

	ping := func(password string) (*redis.Client, error) {
		client := redis.NewClient(redisOptions(cfg, password))
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := client.Ping(ctx).Err(); err != nil {
			_ = client.Close()
			return nil, err
		}
		return client, nil
	}

	client, err := ping(password)
	if err == nil {
		return client, nil
	}
	if password == "" {
		return nil, fmt.Errorf("connect to Redis at %s (db %d): %w", cfg.Addr, cfg.DB, err)
	}

	log.Warn("Redis authentication with the configured password failed, retrying without a password")
	client, fallbackErr := ping("")
	if fallbackErr != nil {
		return nil, fmt.Errorf("connect to Redis at %s (db %d): %v; retry without password: %w", cfg.Addr, cfg.DB, err, fallbackErr)
	}
	return client, nil
}
