redis.replicate_commands()
local t=redis.call('TIME');local now=t[1]*1000+math.floor(t[2]/1000)
if redis.call('HGET',KEYS[5],'binding')~=ARGV[3] then return {'INVALID_ATTEMPT',0} end
local previous=redis.call('HGET',KEYS[5],'result')
if previous~='pending' and previous~=ARGV[1] then return {'INVALID_ATTEMPT',0} end
local cool=redis.call('PTTL',KEYS[4])
if cool>0 then return {'PASSWORD_FAILURE',cool} end
if previous~='pending' then return {'',0} end
redis.call('HSET',KEYS[5],'result',ARGV[1])
if ARGV[1]=='1' then redis.call('DEL',KEYS[3]);return {'',0} end
redis.call('ZREMRANGEBYSCORE',KEYS[3],'-inf',now-900000)
redis.call('ZADD',KEYS[3],now,ARGV[2]);redis.call('PEXPIRE',KEYS[3],900000)
if redis.call('ZCARD',KEYS[3])>=5 then
 redis.call('SET',KEYS[4],'1','PX',900000)
 redis.call('DEL',KEYS[3])
end
-- Fifth failure still belongs to the ordinary authentication failure response.
return {'',0}
