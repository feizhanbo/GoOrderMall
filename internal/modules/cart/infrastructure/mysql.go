package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"ordersys/internal/modules/cart/api"
	"time"
)

type Store struct{ DB *sql.DB }

func (s Store) Check(ctx context.Context) error {
	rows, e := s.DB.QueryContext(ctx, query+" LIMIT 0", 1)
	if e != nil {
		return fmt.Errorf("check cart schema: %w", e)
	}
	return rows.Close()
}

const query = `SELECT i.id,i.sku_id,i.quantity,i.selected,i.version FROM cart_main c
 JOIN cart_item i ON i.cart_id=c.id WHERE c.user_id=? AND c.status='ACTIVE' ORDER BY i.id`

func scan(rows *sql.Rows, e error) ([]api.Item, error) {
	if e != nil {
		return nil, fmt.Errorf("read cart: %w", e)
	}
	defer rows.Close()
	items := []api.Item{}
	for rows.Next() {
		var v api.Item
		if e = rows.Scan(&v.ID, &v.SKUID, &v.Quantity, &v.Selected, &v.Version); e != nil {
			return nil, fmt.Errorf("read cart item: %w", e)
		}
		items = append(items, v)
	}
	return items, rows.Err()
}
func (s Store) List(ctx context.Context, uid uint64) ([]api.Item, error) {
	return scan(s.DB.QueryContext(ctx, query, uid))
}

type Cart struct {
	ctx   context.Context
	tx    *sql.Tx
	id    uint64
	Items []api.Item
}

// All mutations lock the cart first. The unique user key serializes initial creation.
func (s Store) Within(ctx context.Context, uid uint64, create bool, fn func(*Cart) error) error {
	// Only replay local work after a confirmed InnoDB deadlock rollback.
	// A lost connection or uncertain commit must never replay an additive POST.
	for attempt := 0; ; attempt++ {
		tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if e != nil {
			return fmt.Errorf("begin cart: %w", e)
		}
		defer tx.Rollback() // also release the connection on panic
		e = mutate(ctx, tx, uid, create, fn)
		if e == nil {
			if e = tx.Commit(); e != nil {
				return fmt.Errorf("commit cart: %w", e)
			}
			return nil
		}
		if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
			return errors.Join(e, rollback)
		}
		var server *mysql.MySQLError
		if attempt >= 3 || !errors.As(e, &server) || server.Number != 1213 {
			return e
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond * (5 << attempt)):
		}
	}
}
func mutate(ctx context.Context, tx *sql.Tx, uid uint64, create bool, fn func(*Cart) error) error {
	var e error
	if create {
		r, e := tx.ExecContext(ctx, "INSERT INTO cart_main(user_id) VALUES(?) ON DUPLICATE KEY UPDATE id=id", uid)
		if e != nil {
			return fmt.Errorf("ensure cart: %w", e)
		}
		n, e := r.RowsAffected()
		if e != nil || n > 1 {
			return errors.New("unexpected ensure cart result")
		}
	}
	c := Cart{ctx: ctx, tx: tx}
	e = tx.QueryRowContext(ctx, "SELECT id FROM cart_main FORCE INDEX (uk_cart_user) WHERE user_id=? AND status='ACTIVE' FOR UPDATE", uid).Scan(&c.id)
	if errors.Is(e, sql.ErrNoRows) {
		return api.ErrMissing
	}
	if e != nil {
		return fmt.Errorf("lock cart: %w", e)
	}
	// First consistent read after the exclusive cart lock. Every writer uses
	// that lock, so no item range locks are needed across users' empty carts.
	c.Items, e = scan(tx.QueryContext(ctx, "SELECT id,sku_id,quantity,selected,version FROM cart_item WHERE cart_id=? ORDER BY id", c.id))
	if e != nil {
		return e
	}
	return fn(&c)
}
func one(r sql.Result, e error) error {
	if e != nil {
		return fmt.Errorf("write cart item: %w", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return errors.New("unexpected cart item row count")
	}
	return nil
}
func (c *Cart) Save(v *api.Item) error {
	if v.ID == 0 {
		r, e := c.tx.ExecContext(c.ctx, "INSERT INTO cart_item(cart_id,sku_id,quantity,selected) VALUES(?,?,?,?)", c.id, v.SKUID, v.Quantity, v.Selected)
		if e = one(r, e); e != nil {
			return e
		}
		id, e := r.LastInsertId()
		if e != nil {
			return e
		}
		v.ID = uint64(id)
		return nil
	}
	return one(c.tx.ExecContext(c.ctx, "UPDATE cart_item SET version=version+1,quantity=?,selected=? WHERE cart_id=? AND id=? AND sku_id=?", v.Quantity, v.Selected, c.id, v.ID, v.SKUID))
}
func (c *Cart) Delete(id uint64) error {
	return one(c.tx.ExecContext(c.ctx, "DELETE FROM cart_item WHERE cart_id=? AND id=?", c.id, id))
}

func (c *Cart) RemoveVersion(id, version uint64) error {
	r, e := c.tx.ExecContext(c.ctx, "DELETE FROM cart_item WHERE cart_id=? AND id=? AND version=?", c.id, id, version)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n > 1 {
		return errors.New("unexpected cart cleanup count")
	}
	return nil
}
func (s Store) RemovePurchased(ctx context.Context, uid uint64, versions map[uint64]uint64) error {
	err := s.Within(ctx, uid, false, func(c *Cart) error {
		for _, v := range c.Items {
			if version, ok := versions[v.ID]; ok && version > 0 {
				if e := c.RemoveVersion(v.ID, version); e != nil {
					return e
				}
			}
		}
		return nil
	})
	if errors.Is(err, api.ErrMissing) {
		return nil
	}
	return err
}
