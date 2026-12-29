package application

import (
	"context"
	"ordersys/internal/modules/seckill/api"
	db "ordersys/internal/modules/seckill/infrastructure"
	"time"
)

func (s Consumer) Maintain(ctx context.Context, id uint64) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// An active session needs a health probe, not an exclusive lock.
	// Rebuild and close both fence and re-read the authoritative session.
	var epoch uint64
	var open, waiting bool
	err := s.Store.DB.QueryRowContext(ctx, `SELECT s.epoch,
 a.published_at IS NOT NULL AND a.status<>'DISABLED' AND s.admission_enabled=1
 AND s.end_at>UTC_TIMESTAMP(3) AND s.close_epoch IS NULL AND s.rebuild_until IS NULL AND s.settled_at IS NULL,
 EXISTS(SELECT 1 FROM seckill_request WHERE session_id=s.id AND epoch=s.epoch AND status IN ('ACCEPTED','PROCESSING'))
 FROM seckill_session s JOIN seckill_activity a ON a.id=s.activity_id WHERE s.id=?`, id).Scan(&epoch, &open, &waiting)
	if err != nil {
		return err
	}
	if open {
		return s.checkStream(ctx, api.Session{ID: id, Epoch: epoch}, waiting)
	}
	var v api.Session
	var closeVersion, transport uint64
	var paused, expired, drained, unresolved, held, done bool
	e := s.Store.Within(ctx, false, func(t db.Tx) error {
		parent, err := t.Parent(id)
		if err != nil {
			return err
		}
		a, err := t.Activity(parent, true)
		if err != nil {
			return err
		}
		if !a.Published {
			return api.ErrState
		}
		list, err := t.Sessions(parent)
		if err != nil {
			return err
		}
		for _, x := range list {
			if x.ID == id {
				v = x
			}
		}
		if v.ID == 0 {
			return api.ErrMissing
		}
		if err = t.QueryRowContext(ctx, `SELECT COALESCE(close_epoch,0),rebuild_until IS NOT NULL,COALESCE(rebuild_until<=UTC_TIMESTAMP(3),0),drained_at IS NOT NULL,settled_at IS NOT NULL FROM seckill_session WHERE id=? FOR UPDATE`, id).Scan(&closeVersion, &paused, &expired, &drained, &done); err != nil || done || paused {
			return err
		}
		now, err := t.Now()
		if err != nil {
			return err
		}
		if closeVersion == 0 && (!now.Before(v.End.Time) || a.Status == "DISABLED") {
			closeVersion = v.Epoch + 1
			if err = t.One("UPDATE seckill_session SET close_epoch=?,epoch=?,admission_enabled=0,status=IF(status='DISABLED',status,'CLOSED') WHERE id=? AND close_epoch IS NULL", closeVersion, closeVersion, id); err != nil {
				return err
			}
			v.Epoch = closeVersion
		}
		transport = v.Epoch
		if closeVersion != 0 && v.Epoch == closeVersion {
			transport--
		}
		return t.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM seckill_request WHERE session_id=? AND status IN ('PREPARED','ACCEPTED','PROCESSING')),
 EXISTS(SELECT 1 FROM seckill_limit_operation WHERE session_id=? AND status='HELD') OR EXISTS(SELECT 1 FROM seckill_request WHERE session_id=? AND (status='FAILED' OR return_pending=1))`, id, id, id).Scan(&unresolved, &held)
	})
	if e != nil || done {
		return e
	}
	if expired {
		return s.Rebuild(ctx, id)
	}
	if paused {
		return nil
	}
	if closeVersion != 0 && !drained {
		for _, x := range v.Items {
			if _, e = s.Inventory.StopReturn(ctx, quotaKey(v, x), closeVersion); e != nil {
				return e
			}
		}
		if !unresolved {
			for _, x := range v.Items {
				if _, e = s.Inventory.DrainQuota(ctx, quotaKey(v, x), closeVersion); e != nil {
					return e
				}
			}
			e = s.Store.Within(ctx, false, func(t db.Tx) error {
				return t.One("UPDATE seckill_session SET drained_at=UTC_TIMESTAMP(3) WHERE id=? AND close_epoch=? AND drained_at IS NULL", id, closeVersion)
			})
			if e != nil {
				return e
			}
			drained = true
		}
	}
	v.Epoch = transport
	if closeVersion == 0 || unresolved {
		return s.checkStream(ctx, v, unresolved)
	}
	if drained && !held && !unresolved {
		n, err := s.Cache.Pending(ctx, v)
		if err != nil || n != 0 {
			return err
		}
		at := time.Now().UTC()
		for epoch := uint64(1); epoch <= transport; epoch++ {
			v.Epoch = epoch
			if err = s.Cache.Retain(ctx, v, at); err != nil {
				return err
			}
		}
		return s.Store.Within(ctx, false, func(t db.Tx) error {
			return t.One("UPDATE seckill_session SET settled_at=? WHERE id=? AND settled_at IS NULL AND drained_at IS NOT NULL AND rebuild_until IS NULL", at, id)
		})
	}
	return nil
}

func (s Consumer) Maintenance(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var after uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var ids []uint64
		scan, stop := context.WithTimeout(ctx, s.Timeout)
		err := s.Store.Within(scan, true, func(t db.Tx) error {
			rows, e := t.QueryContext(scan, "SELECT id FROM seckill_session WHERE settled_at IS NULL AND warmed_at IS NOT NULL AND id>? ORDER BY id LIMIT 32", after)
			if e != nil {
				return e
			}
			defer rows.Close()
			for rows.Next() {
				var id uint64
				if e = rows.Scan(&id); e != nil {
					return e
				}
				ids = append(ids, id)
			}
			return rows.Err()
		})
		stop()
		if err != nil {
			s.warn("session discovery failed", db.Delivery{})
			continue
		}
		for _, id := range ids {
			if ctx.Err() != nil {
				return
			}
			if e := s.Maintain(ctx, id); e != nil {
				s.warn("session maintenance failed", db.Delivery{Stream: db.Stream{Session: id}})
			}
			after = id
		}
		if len(ids) < 32 {
			after = 0
		}
	}
}

func (s Consumer) missing(ctx context.Context, v api.Session) (bool, error) {
	var list []string
	e := s.Store.Within(ctx, true, func(t db.Tx) error {
		rows, err := t.QueryContext(ctx, "SELECT request_no FROM seckill_request WHERE session_id=? AND epoch=? AND status IN ('ACCEPTED','PROCESSING') AND accepted_at<UTC_TIMESTAMP(3)-INTERVAL 5 SECOND ORDER BY id LIMIT 64", v.ID, v.Epoch)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var no string
			if err = rows.Scan(&no); err != nil {
				return err
			}
			list = append(list, no)
		}
		return rows.Err()
	})
	if e != nil {
		return false, e
	}
	for _, no := range list {
		lost, err := s.Cache.Lost(ctx, v, no)
		if err != nil {
			return false, err
		}
		if lost {
			r, err := s.lookup(ctx, api.Request{No: no})
			if err != nil {
				return false, err
			}
			if r.Epoch == v.Epoch && (r.Status == "ACCEPTED" || r.Status == "PROCESSING") {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s Consumer) checkStream(ctx context.Context, v api.Session, unresolved bool) error {
	ok, err := s.Cache.Healthy(ctx, v)
	if err != nil {
		return err
	}
	if ok && unresolved {
		missing, err := s.missing(ctx, v)
		if err != nil {
			return err
		}
		ok = !missing
	}
	if !ok {
		return s.Rebuild(ctx, v.ID)
	}
	return nil
}
