local key = KEYS[1]
local limit = tonumber(ARGV[1])
local window_ms = tonumber(ARGV[2])

local count = redis.call('INCR', key)
if count == 1 then
  redis.call('PEXPIRE', key, window_ms)
end

if count > limit then
  return {0, 0, redis.call('PTTL', key)}
end
return {1, limit - count, 0}