package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nelvi/internal/config"
	"nelvi/internal/filestore"
)

func openConfiguredBlobStore(cfg config.Config) (filestore.BlobStore, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.BlobBackend)) {
	case "", "local":
		filesDir := strings.TrimSpace(cfg.FilesDir)
		if filesDir == "" {
			filesDir = filepath.Join(cfg.DataDir, "files")
		}
		return filestore.NewLocalBlobStore(filepath.Join(filesDir, "blobs"))
	case "s3":
		accessKey, err := secretValue(cfg.S3AccessKey, cfg.S3AccessKeyFile)
		if err != nil {
			return nil, fmt.Errorf("S3 access key: %w", err)
		}
		secretKey, err := secretValue(cfg.S3SecretKey, cfg.S3SecretKeyFile)
		if err != nil {
			return nil, fmt.Errorf("S3 secret key: %w", err)
		}
		sessionToken, err := secretValue(cfg.S3SessionToken, cfg.S3SessionTokenFile)
		if err != nil {
			return nil, fmt.Errorf("S3 session token: %w", err)
		}
		tempDir := strings.TrimSpace(cfg.S3TempDir)
		if tempDir == "" {
			tempDir = filepath.Join(os.TempDir(), "nelvi-s3")
		}
		return filestore.NewS3BlobStore(filestore.S3Config{
			Endpoint: cfg.S3Endpoint, Region: cfg.S3Region, Bucket: cfg.S3Bucket, Prefix: cfg.S3Prefix,
			AccessKey: accessKey, SecretKey: secretKey, SessionToken: sessionToken,
			PathStyle: cfg.S3PathStyle, InsecureSkipVerify: cfg.S3InsecureSkipVerify, TempDir: tempDir,
			MultipartThreshold: cfg.S3MultipartThreshold, MultipartPartSize: cfg.S3MultipartPartSize,
		})
	default:
		return nil, fmt.Errorf("unsupported NELVI_BLOB_BACKEND %q (expected local or s3)", cfg.BlobBackend)
	}
}

func secretValue(value, filename string) (string, error) {
	value = strings.TrimSpace(value)
	filename = strings.TrimSpace(filename)
	if value != "" && filename != "" {
		return "", errors.New("configure either direct value or file, not both")
	}
	if filename == "" {
		return value, nil
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}
