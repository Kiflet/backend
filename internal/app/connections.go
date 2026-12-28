package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/broker"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
)

// connections are what the app keeps open to the services beside it.
type connections struct {
	// pool is what everything that works for companies goes through: it
	// keeps each to its own rows.
	pool *database.Pool
	// raw is the pool without that, for the live updates, which carry
	// messages between processes and read no company's rows.
	raw *pgxpool.Pool
	// direct goes past PgBouncer, when it is there, for what needs a session
	// of its own.
	direct *database.Direct
	// copied is the standby the web processes read reports and exports from,
	// nil without one.
	copied *database.Copy
	// broker is RabbitMQ, nil without it.
	broker *broker.Broker
	// redis counts the request limits, nil without it.
	redis redis.UniversalClient
}

func connect(cfg *config.Config, raw *pgxpool.Pool, log *slog.Logger) (*connections, error) {
	metrics.WatchPool(func() float64 {
		s := raw.Stat()
		return float64(s.AcquiredConns()) / float64(s.MaxConns())
	})
	c := &connections{raw: raw}
	var err error
	if c.direct, err = database.NewDirect(cfg.Database.DirectURL, raw); err != nil {
		return nil, err
	}
	// The reports and the exports are the web processes'.
	if cfg.Roles.Has("web") {
		if c.copied, err = c.direct.Copy(context.Background(), raw, component(log, "copy")); err != nil {
			return nil, err
		}
	}
	c.pool = database.Guard(raw, c.copied)
	if url := cfg.Queues.RabbitMQURL; url != "" {
		if c.broker, err = broker.Dial(context.Background(), url, component(log, "broker")); err != nil {
			return nil, err
		}
	}
	if cfg.RedisURL != "" {
		if c.redis, err = connectRedis(cfg.RedisURL, log); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// connectRedis makes the Redis client. What the app keeps there can be
// counted again or fetched from Postgres, so Redis is answered quickly or
// not at all: short timeouts and no retries, and an app that starts while
// Redis is down still starts.
func connectRedis(url string, log *slog.Logger) (redis.UniversalClient, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("REDIS_URL: %w", err)
	}
	opts.ClientName = "kiflet"
	opts.DialTimeout = 300 * time.Millisecond
	// One try: the library makes five otherwise, MaxRetries or not.
	opts.DialerRetries = 1
	opts.ReadTimeout = 200 * time.Millisecond
	opts.WriteTimeout = 200 * time.Millisecond
	opts.MaxRetries = -1
	rdb := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.WarnContext(ctx, "redis not answering; request limits are counted per instance until it does",
			logger.Err(err))
	}
	return rdb, nil
}

func (c *connections) close() {
	if c.broker != nil {
		c.broker.Close()
	}
	if c.redis != nil {
		c.redis.Close() //nolint:errcheck // nothing in it is lost
	}
}
