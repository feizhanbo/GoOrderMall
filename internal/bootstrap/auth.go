package bootstrap

import (
	"context"
	"github.com/gin-gonic/gin"
	"ordersys/internal/config"
	"ordersys/internal/modules/admin"
	adminapi "ordersys/internal/modules/admin/api"
	adminhttp "ordersys/internal/modules/admin/transport/http"
	"ordersys/internal/modules/audit"
	cart "ordersys/internal/modules/cart/application"
	cartdb "ordersys/internal/modules/cart/infrastructure"
	carthttp "ordersys/internal/modules/cart/transport/http"
	inventory "ordersys/internal/modules/inventory/application"
	inventoryhttp "ordersys/internal/modules/inventory/transport/http"
	"ordersys/internal/modules/level"
	levelhttp "ordersys/internal/modules/level/transport/http"
	order "ordersys/internal/modules/order/application"
	orderdb "ordersys/internal/modules/order/infrastructure"
	orderhttp "ordersys/internal/modules/order/transport/http"
	pay "ordersys/internal/modules/payment/application"
	paydb "ordersys/internal/modules/payment/infrastructure"
	"ordersys/internal/modules/payment/mock"
	payhttp "ordersys/internal/modules/payment/transport/http"
	point "ordersys/internal/modules/point/application"
	pointdb "ordersys/internal/modules/point/infrastructure"
	pointhttp "ordersys/internal/modules/point/transport/http"
	product "ordersys/internal/modules/product/application"
	cache "ordersys/internal/modules/product/infrastructure"
	producthttp "ordersys/internal/modules/product/transport/http"
	"ordersys/internal/modules/risk"
	riskapi "ordersys/internal/modules/risk/api"
	sec "ordersys/internal/modules/seckill/application"
	secdb "ordersys/internal/modules/seckill/infrastructure"
	sechttp "ordersys/internal/modules/seckill/transport/http"
	"ordersys/internal/modules/user"
	userapi "ordersys/internal/modules/user/api"
	userhttp "ordersys/internal/modules/user/transport/http"
	"ordersys/internal/platform/clientip"
	"ordersys/internal/platform/logger"
	"ordersys/internal/platform/recovery"
)

func attachAuth(ctx context.Context, c config.Config, d *dependencies, r *gin.Engine, log *logger.Logger) error {
	var admins adminapi.Service
	var users userapi.Service
	var risks riskapi.Service
	attachProduct := func() error {
		if !c.Product.Enabled {
			return nil
		}
		svc, e := product.New(ctx, d.db, c.DependencyTimeout, productCache(d, log))
		if e != nil {
			return e
		}
		producthttp.Register(r, svc, admins)
		if c.Seckill.Enabled {
			campaign := sec.Campaigns{Store: secdb.Store{DB: d.db}, Products: svc, Timeout: c.DependencyTimeout, Cache: secdb.Cache{Client: d.redis, Prefix: "ordersys:seckill:"}}
			group := userhttp.Authenticated(r, users)
			sechttp.Register(group, adminhttp.Authenticated(r, admins), campaign, admins)
			if c.Seckill.Admission {
				resolver, err := clientip.New(c.HTTP.TrustedProxies)
				if err != nil {
					return err
				}
				sechttp.RegisterAdmission(group, sec.Admission{Campaigns: campaign, Users: users, Risks: risks}, resolver)
			}
		}
		if c.Cart.Enabled {
			carts, e := cart.New(ctx, d.db, svc, c.DependencyTimeout)
			if e != nil {
				return e
			}
			group := userhttp.Authenticated(r, users)
			carthttp.Register(group, carts)
			if c.Order.Enabled {
				rec, err := orderRecovery(ctx, c, d)
				if err != nil {
					return err
				}
				resolver, err := clientip.New(c.HTTP.TrustedProxies)
				if err != nil {
					return err
				}
				orderhttp.Register(group, order.Service{Recovery: rec, Users: users, Products: svc, Carts: carts, Risks: risks, Log: log}, resolver)
			}
		}
		return nil
	}
	if !c.Auth.Enabled && !c.Admin.Enabled {
		return attachProduct()
	}
	resolver, e := clientip.New(c.HTTP.TrustedProxies)
	if e != nil {
		return e
	}
	risks, e = risk.New(ctx, d.db, d.redis, []byte(c.Risk.HashKey), "ordersys:risk:", c.DependencyTimeout, log)
	if e != nil {
		return e
	}
	if c.Auth.Enabled {
		users, e = user.New(ctx, d.db, []byte(c.Auth.SigningKey), risks, c.Auth.Timeout)
		if e != nil {
			return e
		}
		userhttp.Register(r, users, resolver)
		levelhttp.Register(userhttp.Authenticated(r, users), level.Service{DB: d.db, Timeout: c.DependencyTimeout})
		pointhttp.Register(userhttp.Authenticated(r, users), point.Service{Store: pointdb.Store{DB: d.db}, Timeout: c.DependencyTimeout})
	}
	if c.Admin.Enabled {
		admins, e = admin.New(ctx, d.db, []byte(c.Admin.SigningKey), risks, c.Admin.Timeout)
		if e != nil {
			return e
		}
		audits, e := audit.New(ctx, d.db, c.DependencyTimeout)
		if e != nil {
			return e
		}
		adminhttp.Register(r, admins, resolver, audits)
		levelhttp.RegisterAdmin(adminhttp.Authenticated(r, admins), level.Service{DB: d.db, Timeout: c.DependencyTimeout}, admins)
		recovery.Register(adminhttp.Authenticated(r, admins), recovery.Store{DB: d.db, Timeout: c.DependencyTimeout}, admins)
		if c.Order.Enabled {
			orderhttp.RegisterAdmin(adminhttp.Authenticated(r, admins), order.Recovery{Store: orderdb.Store{DB: d.db, Timeout: c.DependencyTimeout}}, admins)
		}
		if c.Payment.MockEnabled {
			svc, ch, err := paymentService(ctx, c, d, log)
			if err != nil {
				return err
			}
			payhttp.Callback(r, svc.Store, c.Payment.CallbackKey)
			orderhttp.RegisterRefunds(userhttp.Authenticated(r, users), adminhttp.Authenticated(r, admins), order.RefundService{Store: orderdb.Store{DB: d.db, Timeout: c.DependencyTimeout}, Payment: svc.Store}, admins, paydb.RefundWorker{Store: svc.Store, Provider: ch, Log: log})
			payhttp.Register(userhttp.Authenticated(r, users), adminhttp.Authenticated(r, admins), svc, admins, ch)
		}
		if c.Inventory.Enabled {
			inv, err := inventory.New(ctx, d.db, c.DependencyTimeout)
			if err != nil {
				return err
			}
			inventoryhttp.Register(adminhttp.Authenticated(r, admins), inv, admins)
		}
	}
	return attachProduct()
}
func productCache(d *dependencies, log *logger.Logger) cache.Cache {
	return cache.Cache{Client: d.redis, Prefix: "ordersys:product:", Warn: func(msg string, id uint64) { log.Log("warn", msg, map[string]any{"product_id": id}) }}
}

func orderRecovery(ctx context.Context, c config.Config, d *dependencies) (order.Recovery, error) {
	inv, e := inventory.New(ctx, d.db, c.DependencyTimeout)
	if e != nil {
		return order.Recovery{}, e
	}
	cartStore := cartdb.Store{DB: d.db}
	checkCtx, cancel := context.WithTimeout(ctx, c.DependencyTimeout)
	defer cancel()
	if err := cartStore.Check(checkCtx); err != nil {
		return order.Recovery{}, err
	}
	rec := order.Recovery{Store: orderdb.Store{DB: d.db, Timeout: c.DependencyTimeout}, Inventory: inv, Points: point.Service{Store: pointdb.Store{DB: d.db}, Timeout: c.DependencyTimeout}, Cart: cartStore}
	return rec, rec.Check(ctx)
}

func paymentService(ctx context.Context, c config.Config, d *dependencies, log *logger.Logger) (pay.Service, mock.Channel, error) {
	store := paydb.Store{DB: d.db, Timeout: c.DependencyTimeout, Env: c.Env, RefundLog: log}
	ch := mock.Channel{Store: store}
	svc := pay.Service{Store: store, Orders: orderdb.Store{DB: d.db, Timeout: c.DependencyTimeout}, Channel: ch, Log: log}
	return svc, ch, store.Check(ctx)
}
