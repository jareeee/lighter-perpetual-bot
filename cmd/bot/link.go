package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/store"
)

// storeRetry is the time between tries to reach the database again. It is a
// variable for the tests.
var storeRetry = 30 * time.Second

// storeTimeout is how long one write may take.
const storeTimeout = 30 * time.Second

// connection is what a link needs of a store.
type connection interface {
	Lock(ctx context.Context, id string) error
	Broken() bool
	Close(ctx context.Context) error
}

// link is the way to one account in the database. It holds the account's
// lock, and connects again when the connection was lost: the computer may
// sleep between two steps. C is an interface type.
type link[C connection] struct {
	id   string
	log  io.Writer
	dial func(ctx context.Context) (C, error)
	conn C // nil while not connected
}

// open connects and takes the account's lock.
func (l *link[C]) open(ctx context.Context) error {
	conn, err := l.dial(ctx)
	if err != nil {
		return err
	}
	// The server can take a moment to notice that an earlier process ended.
	for try := 1; ; try++ {
		if err = conn.Lock(ctx, l.id); !errors.Is(err, store.ErrLocked) || try == 5 {
			break
		}
		if end := settle.WaitUntil(ctx, time.Now().Add(storeRetry/30)); end != nil {
			err = end
			break
		}
	}
	if err != nil {
		_ = conn.Close(context.WithoutCancel(ctx)) // the first error says more
		return err
	}
	l.conn = conn
	return nil
}

func (l *link[C]) close() {
	if any(l.conn) != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.conn.Close(ctx) // everything is committed
		var none C
		l.conn = none
	}
}

// write runs a write that can be repeated without storing twice. While the
// database cannot be reached it tries again.
func (l *link[C]) write(ctx context.Context, do func(context.Context, C) error) error {
	for {
		var err error
		if any(l.conn) == nil {
			err = l.open(ctx)
		}
		if err == nil {
			// An interrupt must not leave open whether it is stored.
			limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
			err = do(limited, l.conn)
			cancel()
			if err == nil {
				return nil
			}
			if !l.conn.Broken() {
				return err // such as ErrConflict: it would only repeat
			}
			l.close()
		}
		fmt.Fprintf(l.log, "%v; trying again in %v\n", err, storeRetry)
		if err := settle.WaitUntil(ctx, time.Now().Add(storeRetry)); err != nil {
			return err
		}
	}
}
