package application

import (
	"context"
	"ordersys/internal/modules/user/api"
	"ordersys/internal/modules/user/domain"
	"ordersys/internal/shared/contract"
	"strconv"
)

func addressView(a domain.Address) api.Address {
	return api.Address{Default: a.Default, AddressSnapshot: api.AddressSnapshot{ID: contract.ID(strconv.FormatUint(a.ID, 10)), RecipientName: a.RecipientName, Phone: a.Phone, Province: a.Province, City: a.City, District: a.District, Detail: a.Detail, PostalCode: a.PostalCode}}
}
func (s *Service) addressTx(ctx context.Context, id api.Identity, fn func(Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.store.Within(ctx, func(tx Tx) error {
		if _, _, _, err := active(tx, id); err != nil {
			return err
		}
		return fn(tx)
	})
}
func (s *Service) ListAddresses(ctx context.Context, id api.Identity) (api.AddressList, error) {
	var list api.AddressList
	err := s.addressTx(ctx, id, func(tx Tx) error {
		rows, e := tx.Addresses(id.UserID)
		if e != nil {
			return e
		}
		list.Items = make([]api.Address, len(rows))
		for i, a := range rows {
			list.Items[i] = addressView(a)
		}
		return nil
	})
	if err != nil {
		return api.AddressList{}, err
	}
	return list, nil
}
func (s *Service) GetAddress(ctx context.Context, id api.Identity, key uint64) (api.Address, error) {
	var a domain.Address
	err := s.addressTx(ctx, id, func(tx Tx) error { var e error; a, e = tx.Address(id.UserID, key); return e })
	if err != nil {
		return api.Address{}, err
	}
	return addressView(a), nil
}

// GetAddressSnapshot accepts the trusted caller's authenticated owner and an explicit address.
func (s *Service) GetAddressSnapshot(ctx context.Context, uid, key uint64) (api.AddressSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var a domain.Address
	err := s.store.Within(ctx, func(tx Tx) error {
		u, e := tx.User(uid)
		if e != nil {
			return e
		}
		if u.Deleted || u.Status != "NORMAL" {
			return api.Fail("UNAUTHORIZED")
		}
		a, e = tx.Address(uid, key)
		return e
	})
	if err != nil {
		return api.AddressSnapshot{}, err
	}
	return addressView(a).AddressSnapshot, nil
}
func mergeAddress(a *domain.Address, p api.AddressInput) error {
	if p == (api.AddressInput{}) {
		return api.Fail("VALIDATION_ERROR")
	}
	if p.RecipientName != nil {
		a.RecipientName = *p.RecipientName
	}
	if p.Phone != nil {
		a.Phone = *p.Phone
	}
	if p.Province != nil {
		a.Province = *p.Province
	}
	if p.City != nil {
		a.City = *p.City
	}
	if p.District != nil {
		a.District = *p.District
	}
	if p.Detail != nil {
		a.Detail = *p.Detail
	}
	if p.PostalSet || p.PostalCode != nil {
		a.PostalCode = p.PostalCode
	}
	if p.Default != nil {
		a.Default = *p.Default
	}
	if !a.Valid() {
		return api.Fail("VALIDATION_ERROR")
	}
	return nil
}
func (s *Service) CreateAddress(ctx context.Context, id api.Identity, p api.AddressInput) (api.Address, error) {
	return s.writeAddress(ctx, id, 0, p)
}
func (s *Service) UpdateAddress(ctx context.Context, id api.Identity, key uint64, p api.AddressInput) (api.Address, error) {
	if key == 0 {
		return api.Address{}, api.Fail("VALIDATION_ERROR")
	}
	return s.writeAddress(ctx, id, key, p)
}
func (s *Service) writeAddress(ctx context.Context, id api.Identity, key uint64, p api.AddressInput) (api.Address, error) {
	var a domain.Address
	err := s.addressTx(ctx, id, func(tx Tx) error {
		count, rows, e := tx.LockAddresses(id.UserID, key)
		if e != nil {
			return e
		}
		if key != 0 {
			for _, row := range rows {
				if row.ID == key {
					a = row
					break
				}
			}
			if a.ID == 0 {
				return api.Fail("RESOURCE_NOT_FOUND")
			}
		}
		if e = mergeAddress(&a, p); e != nil {
			return e
		}
		if key == 0 {
			if count >= domain.AddressLimit {
				return api.Fail("ADDRESS_LIMIT_EXCEEDED")
			}
			if count == 0 {
				a.Default = true
			}
		}
		if a.Default {
			for _, old := range rows {
				if old.Default && old.ID != key {
					old.Default = false
					if e = tx.SaveAddress(id.UserID, old); e != nil {
						return e
					}
				}
			}
		}
		if key != 0 {
			return tx.SaveAddress(id.UserID, a)
		}
		a.ID, e = tx.InsertAddress(id.UserID, a)
		return e
	})
	if err != nil {
		return api.Address{}, err
	}
	return addressView(a), nil
}
func (s *Service) DeleteAddress(ctx context.Context, id api.Identity, key uint64) error {
	return s.addressTx(ctx, id, func(tx Tx) error { return tx.RemoveAddress(id.UserID, key) })
}
