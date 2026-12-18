package kanban

import (
	"context"
	"database/sql"
	"time"
)

// Watch sends after each change that another connection commits. The channel
// has a buffer of 1 and coalesces changes. It is closed when ctx ends.
// It holds one dedicated connection and polls PRAGMA data_version.
// When the read fails, it pins a new connection and sends, because it can have missed a change.
func (s *Service) Watch(ctx context.Context, interval time.Duration) (<-chan struct{}, error) {
	conn, last, err := s.watchConn(ctx)
	if err != nil {
		return nil, err
	}
	ch := make(chan struct{}, 1)
	go func() {
		defer close(ch)
		defer func() { conn.Close() }()
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			v, err := dataVersion(ctx, conn)
			if err != nil {
				// The next tick tries again when no connection comes. data_version of a new connection
				// does not compare with last, so last gets a different value, and the code below sends.
				next, nextVersion, err := s.watchConn(ctx)
				if err != nil {
					continue
				}
				conn.Close()
				conn, v, last = next, nextVersion, nextVersion-1
			}
			if v == last {
				continue
			}
			last = v
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}()
	return ch, nil
}

// watchConn pins one connection for Watch and returns its data_version.
func (s *Service) watchConn(ctx context.Context) (*sql.Conn, int64, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, 0, err
	}
	v, err := dataVersion(ctx, conn)
	if err != nil {
		conn.Close()
		return nil, 0, err
	}
	if s.watchHook != nil {
		s.watchHook(conn)
	}
	return conn, v, nil
}

func dataVersion(ctx context.Context, conn *sql.Conn) (int64, error) {
	var v int64
	err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v)
	return v, err
}
