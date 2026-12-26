"""S1 contract acceptance cases, deliberately independent of schema generation."""
import copy

EXPECTED_OPERATIONS = set()
for methods, path in [
    ('POST','/api/v1/auth/register'), ('POST','/api/v1/auth/login'),
    ('POST','/api/v1/auth/refresh'), ('POST','/api/v1/auth/logout'),
    ('POST','/admin/api/v1/auth/login'), ('POST','/admin/api/v1/auth/refresh'),
    ('POST','/admin/api/v1/auth/logout'), ('GET PATCH','/api/v1/users/me'),
    ('GET POST','/api/v1/users/me/addresses'),
    ('GET PATCH DELETE','/api/v1/users/me/addresses/{address_id}'),
    ('PUT','/api/v1/users/me/addresses/{address_id}/default'),
    ('GET','/api/v1/categories'), ('GET','/api/v1/products'),
    ('GET','/api/v1/products/{product_id}'), ('GET','/api/v1/skus/{sku_id}'),
    ('GET','/api/v1/cart'), ('POST','/api/v1/cart/items'),
    ('PATCH DELETE','/api/v1/cart/items/{item_id}'),
    ('GET POST','/admin/api/v1/categories'),
    ('GET PATCH','/admin/api/v1/categories/{category_id}'),
    ('GET POST','/admin/api/v1/products'),
    ('GET PATCH','/admin/api/v1/products/{product_id}'),
    ('POST','/admin/api/v1/products/{product_id}/publish'),
    ('POST','/admin/api/v1/products/{product_id}/unpublish'),
    ('GET POST','/admin/api/v1/products/{product_id}/skus'),
    ('GET PATCH','/admin/api/v1/skus/{sku_id}'),
    ('GET','/admin/api/v1/audit-logs'),
]:
    EXPECTED_OPERATIONS.update((method,path) for method in methods.split())


def check_boundaries(validator, fixtures, event):
    count = 0

    def check(name, value, valid):
        nonlocal count
        assert validator('api/schemas/bas.json', name).is_valid(value) == valid, (name, valid)
        count += 1

    def change(name, key, value, valid=False):
        sample = copy.deepcopy(fixtures[name])
        sample[key] = value
        check(name, sample, valid)

    for value in ['abc','1abc','a-bc','中文账户',' alice','a'*33]:
        change('Credentials','account',value)
    for value in ['Ab_1','a'*32]:
        change('Credentials','account',value,True)
    for value in ['x'*11,'x'*65,'汉'*25,'\ud800'*12]:
        change('Credentials','password',value)
    for value in ['x'*12,'x'*64,'汉'*24,'  spaces are kept  ']:
        change('Credentials','password',value,True)
    for name in ['Credentials','ProfilePatch','AddressCreate','ProductCreate','SKUCreate','CartAdd']:
        change(name,'unexpected',True)
    for name in ['ProfilePatch','AddressPatch','CategoryPatch','ProductPatch','SKUPatch','CartPatch']:
        check(name,{},False)
    for field in ['status','points','level','username','password','mobile','email']:
        change('ProfilePatch',field,'changed')
    for url in ['http://example.com/a','javascript:alert(1)','https:///a']:
        change('ProfilePatch','avatar_url',url)
    change('ProfilePatch','avatar_url',None,True)
    change('ProfilePatch','avatar_url','https://example.com/a',True)
    for value in [0,901]: change('UserTokens','expires_in',value)
    change('UserTokens','expires_in',1,True)
    change('UserTokens','password_hash','hash')
    for value in [1,'0','01','18446744073709551616']:
        change('CartAdd','sku_id',value)
    change('CartAdd','sku_id','18446744073709551615',True)
    for name,key in [('Address','is_default'),('CartItem','selected')]: change(name,key,1)
    change('AddressList','items',[fixtures['Address']]*21)
    change('Category','level',4)
    change('CategoryCreate','parent_id',None,True)
    change('ProductCreate','images',['https://example.com/a']*9,True)
    change('ProductCreate','images',['https://example.com/a']*10)
    change('ProductCreate','images',[],True)
    change('ProductCreate','description','汉'*21846)
    change('ProductCreate','description','汉'*21845,True)
    for name in ['CategoryPatch','ProductPatch','SKUPatch']:
        check(name,{'reason':'only reason'},False)
    for value in [0,-1,1.5,18446744073709551616,'100']:
        change('SKUCreate','sale_price',value)
    change('SKUCreate','sale_price',18446744073709551615,True)
    change('SKUCreate','market_price',0,True)
    change('SKUCreate','market_price',-1)
    change('SKUCreate','currency','USD')
    change('ProductPatch','status','ON_SALE')
    for value in [0,1000,-1,1.5]: change('CartAdd','quantity',value)
    change('CartAdd','quantity',999,True)
    change('Cart','items',[fixtures['CartItem']]*201)
    change('CartItem','product',None)
    unavailable = dict(fixtures['CartItem'],available=False,unavailable_reason='PRODUCT_UNAVAILABLE',product=None,sku=None)
    check('CartItem',unavailable,True)
    for field in ['password','password_hash','refresh_token','token_hash','mobile','email','address']:
        change('AuditSnapshot',field,'must not leak')
    change('AuditPayload','operator_id',None)
    change('AuditPayload','module','admin')
    change('AuditPayload','target_type','Admin')
    bootstrap = dict(fixtures['AuditPayload'],operator_type='BOOTSTRAP',operator_id=None,module='admin',action='admin.create',target_type='Admin')
    check('AuditPayload',bootstrap,True)
    for field, value in [('event_type','Unknown'),('event_version',2),('occurred_at','2026-11-13T00:00:00Z'),('producer','admin'),('password','must not leak')]:
        bad = dict(event, **{field:value})
        assert not validator('api/events/admin-operation-recorded.v1.json').is_valid(bad),field
        count += 1
    return count
