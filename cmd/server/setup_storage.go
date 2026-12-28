package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kiflet/backend/pkg/storage/garage"
)

// setupStorage makes Garage ready for the app: the layout, the app's key
// and bucket, its CORS and lifecycle rules (pkg/storage/garage). The deploy
// runs it before the app starts, every time; it changes only what is
// missing. It reads its settings from the environment alone, without the
// app's (config.Load would make the app's secret):
//
//	GARAGE_ADMIN_URL      the admin API, http://garage:3903 by default
//	GARAGE_ADMIN_TOKEN    or GARAGE_ADMIN_TOKEN_FILE
//	GARAGE_NODES          the addresses of the machines with a node each,
//	                      separated by commas; empty with only this one
//	S3_BUCKET, S3_ACCESS_KEY, S3_SECRET_KEY   the app's, as the app has them
//	PUBLIC_URL            the origin allowed to use presigned URLs (CORS)
//	GARAGE_EXPIRE_DAYS    delete objects this old; unset keeps them
func setupStorage(ctx context.Context, log *slog.Logger, _ []string) error {
	token := os.Getenv("GARAGE_ADMIN_TOKEN")
	if f := os.Getenv("GARAGE_ADMIN_TOKEN_FILE"); f != "" {
		raw, err := os.ReadFile(f) //nolint:gosec // G304: the secret file the operator names
		if err != nil {
			return fmt.Errorf("GARAGE_ADMIN_TOKEN_FILE: %w", err)
		}
		token = strings.TrimSpace(string(raw))
	}
	if token == "" {
		return errors.New("set GARAGE_ADMIN_TOKEN (or GARAGE_ADMIN_TOKEN_FILE), " +
			"the admin token Garage was started with")
	}
	peers := strings.FieldsFunc(os.Getenv("GARAGE_NODES"), func(r rune) bool { return r == ',' || r == ' ' })
	expire, err := intEnv("GARAGE_EXPIRE_DAYS", 0)
	if err != nil {
		return err
	}
	adminURL := os.Getenv("GARAGE_ADMIN_URL")
	if adminURL == "" {
		adminURL = "http://garage:3903"
	}
	key := garage.Key{ID: os.Getenv("S3_ACCESS_KEY"), Secret: os.Getenv("S3_SECRET_KEY"), Name: "kiflet-app"}
	bucket := garage.Bucket{
		Name:   os.Getenv("S3_BUCKET"),
		Grants: []garage.Grant{{KeyID: key.ID, Read: true, Write: true, Owner: true}},
		// A phone that gave up halfway through a large upload leaves parts.
		AbortUploadsDays: 1,
		ExpireDays:       expire,
	}
	if origin := strings.TrimRight(os.Getenv("PUBLIC_URL"), "/"); origin != "" {
		bucket.CORSOrigins = []string{origin}
	}
	c := &garage.Client{URL: adminURL, Token: token, Log: func(format string, args ...any) {
		log.InfoContext(ctx, "setting up storage", slog.String("step", fmt.Sprintf(format, args...)))
	}}
	plan := garage.Plan{
		Nodes: max(1, len(peers)), Peers: peers, Keys: []garage.Key{key}, Buckets: []garage.Bucket{bucket},
	}
	if err := c.Apply(ctx, plan, 5*time.Minute); err != nil {
		return fmt.Errorf("garage: %w", err)
	}
	log.InfoContext(ctx, "storage ready", slog.String("bucket", bucket.Name))
	return nil
}

func intEnv(name string, def int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s: %q isn't a whole number", name, v)
	}
	return n, nil
}
