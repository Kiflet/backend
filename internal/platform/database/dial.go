package database

import (
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// silence is how long a database machine may say nothing before a
// connection to it is given up on. One that is switched off, or cut off,
// closes nothing: a query sent to it would wait for a quarter of an hour,
// and a connection that only listens for minutes, while the copy that has
// taken over (docs/deploy.md, "A copy of the database") waits for work.
const silence = 15 * time.Second

// dialer notices that silence: probes when nothing is being sent, and a
// limit on how long what was sent may go unacknowledged.
var dialer = net.Dialer{
	KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: silence / 3, Interval: silence / 3, Count: 2},
	Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		if cerr := c.Control(func(fd uintptr) { err = setUserTimeout(fd, silence) }); cerr != nil {
			return cerr
		}
		return err
	},
}

// PoolConfig reads the address the app's pool connects to. It may name
// several databases, with commas and target_session_attrs=read-write: the
// one that takes writes is used.
func PoolConfig(url string) (*pgxpool.Config, error) {
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	watch(config.ConnConfig)
	return config, nil
}

func watch(config *pgx.ConnConfig) { config.DialFunc = dialer.DialContext }
