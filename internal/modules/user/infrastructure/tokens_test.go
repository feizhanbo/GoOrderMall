package infrastructure

import (
	"github.com/golang-jwt/jwt/v5"
	"strings"
	"testing"
	"time"
)

func TestJWTStrictClaims(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	codec, e := NewTokens(key)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now().Add(-time.Second)
	raw, e := codec.Sign(1, 2, now, now.Add(15*time.Minute), "jti")
	if e != nil {
		t.Fatal(e)
	}
	u, s, e := codec.Verify(raw)
	if e != nil || u != 1 || s != 2 {
		t.Fatal(u, s, e)
	}
	base := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": "1", "sid": "2", "realm": "USER", "iss": "ordersys", "aud": "ordersys-user", "jti": "id", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()}
	}
	for _, field := range []string{"sub", "sid", "realm", "iss", "aud", "jti", "iat", "exp"} {
		c := base()
		delete(c, field)
		v, e := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(key)
		if e != nil {
			t.Fatal(e)
		}
		if _, _, e = codec.Verify(v); e == nil {
			t.Fatal("missing claim accepted", field)
		}
	}
	for _, pair := range []struct {
		k string
		v interface{}
	}{{"sub", "01"}, {"sid", "0"}, {"realm", "ADMIN"}, {"iss", "other"}, {"aud", "ordersys-admin"}, {"iat", time.Now().Add(time.Hour).Unix()}, {"exp", now.Add(-time.Hour).Unix()}, {"exp", now.Add(time.Hour).Unix()}} {
		c := base()
		c[pair.k] = pair.v
		v, e := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(key)
		if e != nil {
			t.Fatal(e)
		}
		if _, _, e = codec.Verify(v); e == nil {
			t.Fatal("invalid claim", pair.k)
		}
	}
	for _, method := range []jwt.SigningMethod{jwt.SigningMethodHS384, jwt.SigningMethodNone} {
		var k interface{} = key
		if method == jwt.SigningMethodNone {
			k = jwt.UnsafeAllowNoneSignatureType
		}
		v, e := jwt.NewWithClaims(method, base()).SignedString(k)
		if e != nil {
			t.Fatal(e)
		}
		if _, _, e = codec.Verify(v); e == nil {
			t.Fatal("algorithm accepted", method.Alg())
		}
	}
	other, _ := NewTokens([]byte(strings.Repeat("z", 32)))
	if _, _, e = other.Verify(raw); e == nil {
		t.Fatal("wrong key")
	}
	if _, _, e = codec.Verify(strings.Repeat("x", 4097)); e == nil {
		t.Fatal("oversize token")
	}
}
