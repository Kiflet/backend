package config

// Database is where Postgres is.
type Database struct {
	URL string
	// DirectURL reaches Postgres itself when URL goes through PgBouncer, for
	// what needs a session of its own (internal/platform/database, Direct).
	// Empty, it is URL.
	DirectURL string
	// MaxConns is the most connections this process opens to the database.
	// All processes' together stay under Postgres's max_connections
	// (docs/deploy.md, "Database connections").
	MaxConns int
	// AutoMigrate applies pending migrations at startup.
	AutoMigrate bool
}

func loadDatabase(c *Config) (err error) {
	c.Database = Database{
		URL:       text("DATABASE_URL", "postgres://logistics:logistics@localhost:5434/logistics?sslmode=disable"),
		DirectURL: text("DATABASE_DIRECT_URL", ""),
	}
	if c.Database.AutoMigrate, err = yes("AUTO_MIGRATE", true); err != nil {
		return err
	}
	// Below five, the connections a process keeps to itself (the jobs' and
	// the relay's locks, listening for updates) leave requests none.
	c.Database.MaxConns, err = number("DB_MAX_CONNS", 20, between(5, 1000), "a number of connections, 5 to 1000")
	return err
}
