local key = KEYS[1]
local limit = tonumber(ARGV[1])
local window_ms = tonumber(ARGV[2])
local now_ms = tonumber(ARGV[3])

if now_ms == 0 then
  local t = redis.call('TIME')
  now_ms = t[1] * 1000 + math.floor(t[2] / 1000)
end

local idx = math.floor(now_ms / window_ms)
local wkey = key .. ':' .. string.format('%d', idx)

local count = redis.call('INCR', wkey)
if count == 1 then
  redis.call('PEXPIRE', wkey, window_ms * 2)
end

if count > limit then
  return {0, 0, (idx + 1) * window_ms - now_ms}
end
return {1, limit - count, 0}