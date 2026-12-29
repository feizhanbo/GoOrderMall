package application

import (
	"context"
	"encoding/json"
	"ordersys/internal/modules/inventory/api"
	"ordersys/internal/modules/inventory/domain"
	db "ordersys/internal/modules/inventory/infrastructure"
	order "ordersys/internal/modules/order/api"
	"ordersys/internal/platform/inbox"
	"ordersys/internal/platform/tasks"
	"ordersys/internal/shared/event"
	"strconv"
)

func (s *Service) ConsumePaid(ctx context.Context, e event.Envelope) error {
	var x order.Paid
	if e.Validate() != nil || e.EventType != "OrderPaid" || e.EventVersion != 1 || e.Producer != "order" || e.AggregateType != "Order" || json.Unmarshal(e.Payload, &x) != nil || x.Order != string(e.AggregateID) || x.Amount == 0 || x.Currency != "CNY" || x.At.IsZero() || x.Payment == "" || x.Reservation == "" {
		return tasks.Permanent(api.ErrInvalid)
	}
	return s.run(ctx, false, func(t db.Tx) error {
		in, err := inbox.Bind(t.Tx, s.timeout)
		if err != nil {
			return err
		}
		_, err = in.Process(t.Ctx, "inventory.order.paid.v1", e, func(ctx context.Context) error {
			var uid uint64
			var request string
			if err := t.QueryRowContext(ctx, "SELECT user_id,COALESCE(seckill_request_no,'') FROM inventory_reservation WHERE reservation_no=? AND BINARY reservation_no=? AND BINARY biz_no=? AND biz_type IN ('NORMAL','SECKILL')", x.Reservation, x.Reservation, x.Order).Scan(&uid, &request); err != nil {
				return err
			}
			if strconv.FormatUint(uid, 10) != x.User {
				return tasks.Permanent(api.ErrInvalid)
			}
			if request != "" {
				_, err := s.finishQuotaTx(t, api.QuotaDecision{RequestNo: request, OrderNo: x.Order, ReservationNo: x.Reservation}, domain.Confirm)
				return err
			}
			return s.finishTx(t, x.Reservation, api.Confirmed, domain.Confirm)
		})
		return err
	})
}
