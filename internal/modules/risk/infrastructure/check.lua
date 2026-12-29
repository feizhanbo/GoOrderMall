-- Redis 5 compatible; no automatic retries on unknown command outcomes.
redis.replicate_commands()
local t=redis.call('TIME'); local now=t[1]*1000+math.floor(t[2]/1000)
local function remaining(key,window,limit)
 redis.call('ZREMRANGEBYSCORE',key,'-inf',now-window)
 if redis.call('ZCARD',key)<limit then return 0 end
 local first=redis.call('ZRANGE',key,0,0,'WITHSCORES')
 return math.max(1,tonumber(first[2])+window-now)
end
if ARGV[1]=='SECKILL' then
 local ip=remaining(KEYS[1],10000,100)
 local user=remaining(KEYS[2],10000,5)
 if redis.call('ZSCORE',KEYS[2],ARGV[2]) then return {'',0} end
 if ip>user then return {'SECKILL_IP',ip} end
 if user>0 then return {'SECKILL_USER',user} end
 for i=1,2 do
  redis.call('ZADD',KEYS[i],now,ARGV[2])
  redis.call('PEXPIRE',KEYS[i],10000)
 end
 return {'',0}
end
if ARGV[1]=='ORDER_CREATE' then
 local ip=remaining(KEYS[1],60000,60)
 local user=remaining(KEYS[2],60000,10)
 if ip>user then return {'ORDER_IP',ip} end
 if user>0 then return {'ORDER_USER',user} end
 for i=1,2 do
  redis.call('ZADD',KEYS[i],now,ARGV[2])
  redis.call('PEXPIRE',KEYS[i],60000)
 end
 return {'',0}
end
local a=remaining(KEYS[1],60000,30)
local b=0
if ARGV[1]=='REGISTER' then b=remaining(KEYS[2],3600000,10) end
if a>0 or b>0 then
 if b>a then return {'REGISTER_IP',b} end
 return {'AUTH_IP',a}
end
-- A successful IP admission consumes quota even if account cooldown denies next.
redis.call('ZADD',KEYS[1],now,ARGV[2]);redis.call('PEXPIRE',KEYS[1],60000)
if ARGV[1]=='REGISTER' then redis.call('ZADD',KEYS[2],now,ARGV[2]);redis.call('PEXPIRE',KEYS[2],3600000) end
if ARGV[1]=='LOGIN' then
 local cool=redis.call('PTTL',KEYS[4]);if cool>0 then return {'PASSWORD_FAILURE',cool} end
 redis.call('HSET',KEYS[5],'binding',ARGV[3],'result','pending')
 redis.call('PEXPIRE',KEYS[5],900000)
end
return {'',0}
