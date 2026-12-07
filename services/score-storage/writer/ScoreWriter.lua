-- Stores the halves of one ScoreEvent in the projection, in one round trip and atomically,
-- so no other writer can change the student's scores between the read and the write.
-- When a half changed, the change is added to the outbox in the same step: it is in Redis
-- exactly when the projection is, and stays there until it is written to the scores changes feed.
--
-- KEYS[1] the student's discipline scores hash: a field per half, "<lesson id>:<lesson part>"
-- KEYS[2] the discipline totals sorted set: a member per student
-- KEYS[3] the discipline's semester update time: "<semester><unix time>"
-- KEYS[4] the student's disciplines set
-- KEYS[5] the outbox stream of the scores changes feed
--
-- ARGV[1] the student, ARGV[2] the discipline, ARGV[3] the semester, ARGV[4] the ScoreEvent as JSON,
-- then three per half: its field, its value ("" when it is deleted), its update time in unix seconds.
--
-- Returns the ID of the outbox entry ("" when no half changed), then one string per half, in the
-- order of ARGV: "=" when the half matched the stored state, otherwise the stored value it replaced
-- ("" when there was none). The outbox entry holds the event, field "event", and these strings
-- as a JSON array, field "stored": what the change event is made of.

local absentScoreValue = -999999

local result = {}
local changes = {}
local scoreDiff = 0
local lastUpdatedAt, lastUpdatedAtArg

for i = 5, #ARGV, 3 do
    local field, value, updatedAt = ARGV[i], ARGV[i + 1], ARGV[i + 2]

    local storedArg = redis.call('HGET', KEYS[1], field)
    local storedIsDeleted = storedArg == false
    local storedValue = 0
    if not storedIsDeleted then
        storedValue = tonumber(storedArg)
        if storedValue == nil then
            return redis.error_reply('ERR stored score is not a number: ' .. KEYS[1] .. ' ' .. field)
        end
    end

    local isDeleted = value == ''
    local newValue = 0
    if not isDeleted then
        newValue = tonumber(value)
    end

    if isDeleted == storedIsDeleted and newValue == storedValue then
        -- the stored state equals the event: the value matches, or the half is already deleted
        result[#result + 1] = '='
    else
        result[#result + 1] = storedArg or ''
        changes[#changes + 1] = { field, value }

        if storedValue ~= absentScoreValue then
            scoreDiff = scoreDiff - storedValue
        end
        if newValue ~= absentScoreValue then
            scoreDiff = scoreDiff + newValue
        end
        if lastUpdatedAt == nil or tonumber(updatedAt) > lastUpdatedAt then
            lastUpdatedAt, lastUpdatedAtArg = tonumber(updatedAt), updatedAt
        end
    end
end

if #changes == 0 then
    table.insert(result, 1, '')
    return result
end

local disciplineLastUpdate = ARGV[3] .. lastUpdatedAtArg
local storedDisciplineLastUpdate = redis.call('GET', KEYS[3])
if storedDisciplineLastUpdate == false or disciplineLastUpdate > storedDisciplineLastUpdate then
    redis.call('SET', KEYS[3], disciplineLastUpdate)
end

for _, change in ipairs(changes) do
    if change[2] == '' then
        redis.call('HDEL', KEYS[1], change[1])
    else
        redis.call('HSET', KEYS[1], change[1], change[2])
    end
end

if scoreDiff ~= 0 then
    -- %.17g keeps every digit of the double: Lua's own number to string conversion keeps 14
    redis.call('ZINCRBY', KEYS[2], string.format('%.17g', scoreDiff), ARGV[1])
end

redis.call('SADD', KEYS[4], ARGV[2])

local outboxId = redis.call('XADD', KEYS[5], '*', 'event', ARGV[4], 'stored', cjson.encode(result))
table.insert(result, 1, outboxId)
return result
