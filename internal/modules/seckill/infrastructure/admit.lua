-- Redis 5. All counters and the request marker share one hash mutation.
redis.replicate_commands()
local h,stream=KEYS[1],KEYS[2]
local mode,no,sku,user,q=ARGV[1],ARGV[2],ARGV[3],ARGV[4],tonumber(ARGV[5])
local function get(k) return redis.call('HGET',h,k) end
local mark='request:'..no
local stock=sku..':available'
local buyer=sku..':user:'..user
local busy='SYSTEM_BUSY'
if redis.call('TYPE',h).ok~='hash' or get('epoch')~=ARGV[6] then return busy end
local prior=get(mark)
local function decimal(v)
 return v and (v=='0' or string.match(v,'^[1-9]%d*$')) and (#v<20 or (#v==20 and v<='18446744073709551615'))
end
-- Only the delta and individual digits are converted to doubles.
local function change(v,n)
 local s=''
 for i=#v,1,-1 do
  local d=tonumber(string.sub(v,i,i))+n
  s=tostring(d%10)..s
  n=math.floor(d/10)
 end
 if n<0 then return nil end
 if n>0 then s=tostring(n)..s end
 s=string.gsub(s,'^0+','')
 return s=='' and '0' or s
end
local available=get(stock)
local used=get(buyer) or '0'
if not decimal(available) or not decimal(used) or tonumber(used)>4294967295 then return busy end
used=tonumber(used)
if mode=='return' and not prior then redis.call('HSET',h,'state','ISOLATED'); return busy end
if mode=='undo' or mode=='return' then
 if prior=='VOID' then return 'OK' end
 if prior and string.sub(prior,1,1)~='!' then
  local restored=change(available,q)
  if used<q or not decimal(restored) then return busy end
  redis.call('HSET',h,stock,restored,buyer,used-q,mark,'VOID')
 else redis.call('HSET',h,mark,'VOID') end
 return 'OK'
end
if prior and string.sub(prior,1,1)=='!' then return string.sub(prior,2) end
if prior=='VOID' then return 'SECKILL_STATE_CONFLICT' end
if mode=='probe' and not prior then return 'SECKILL_STATE_CONFLICT' end
local kind=redis.call('TYPE',stream).ok
if kind~='stream' and (kind~='none' or get('last_stream_id')) then return busy end
if prior then
 local rows=redis.call('XRANGE',stream,prior,prior)
 if #rows==1 and rows[1][2][2]==ARGV[12] then return 'OK' end
 return busy
end
if get('last_stream_id') and #redis.call('XRANGE',stream,get('last_stream_id'),get('last_stream_id'))==0 then
 redis.call('HSET',h,'state','ISOLATED')
 return busy
end
if get('state')~='READY' or get('session')~=ARGV[7] or get('version')~=ARGV[8]
 or get('activity_version')~=ARGV[9] or get(sku..':price')~=ARGV[10]
 or get(sku..':limit')~=ARGV[11] or get('activity')~=ARGV[13]
 or not decimal(get(sku..':quota_version')) then return busy end
local function deny(code)
 redis.call('HSET',h,mark,'!'..code)
 return code
end
local t=redis.call('TIME')
local now=t[1]*1000+math.floor(t[2]/1000)
if now<tonumber(get('start')) or now<tonumber(get('activity_start')) then return deny('SECKILL_NOT_STARTED') end
if now>=tonumber(get('end')) or now>=tonumber(get('activity_end')) then return deny('SECKILL_ENDED') end
if used+q>tonumber(ARGV[11]) then return deny('SECKILL_LIMIT_EXCEEDED') end
local left=change(available,-q)
if not left then return deny('SECKILL_SOLD_OUT') end
local entries=redis.call('XLEN',stream)+1
local id=redis.pcall('XADD',stream,'*','event',ARGV[12])
if type(id)~='string' then
 redis.call('HSET',h,'state','ISOLATED')
 return busy
end
local written=redis.pcall('HSET',h,stock,left,buyer,used+q,mark,id,'last_stream_id',id,'entries',entries)
if type(written)~='number' then
 redis.call('XDEL',stream,id)
 redis.call('HSET',h,'state','ISOLATED')
 return busy
end
return 'OK'
