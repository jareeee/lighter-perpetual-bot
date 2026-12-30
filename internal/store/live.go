package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Live is a connection for shadow and live trading. Like Store, it is one
// connection and not safe for concurrent use.
type Live struct {
	conn *pgx.Conn
}

// OpenLive connects to the database and migrates the tables of shadow and
// live trading, and no others. Its errors never hold the URL or any part of
// it.
func OpenLive(ctx context.Context, url string) (*Live, error) {
	conn, err := openAt(ctx, url, liveSeries)
	if err != nil {
		return nil, err
	}
	return &Live{conn: conn}, nil
}

// Close closes the connection.
func (l *Live) Close(ctx context.Context) error {
	return l.conn.Close(ctx)
}
