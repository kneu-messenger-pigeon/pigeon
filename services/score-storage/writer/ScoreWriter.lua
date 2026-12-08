-- Stores the halves of one ScoreEvent in the projection, in one round trip and atomically,
-- so no other writer can change the student's scores between the read and the write.
-- When a half changed, the change is added to the outbox in the same step: it is in Redis
-- exactly when the projection is, and stays there until it is written to the scores changes feed.
--
-- raw-scores keeps no order per student: the import of an older copy of the DB can come after an edit
-- that realtime-importer wrote, and would put the older score back. So the projection keeps, per half,
-- the update time of the state it holds (T_EV_9.REGDATE), in a hash next to the scores, and rejects
-- a half that differs from the stored state and was updated before it. A tie applies: a deletion of a
-- lesson may leave REGDATE as it was. A deleted half keeps its time there, as a tombstone.
-- An unknown time, zero or less, is never rejected and changes no time; a half without a stored
-- time takes any event, as the scores written before the times were kept.
--
-- KEYS[1] the student's discipline scores hash: a field per half, "<lesson id>:<lesson part>"
-- KEYS[2] the discipline totals sorted set: a member per student
-- KEYS[3] the discipline's semester update time: "<semester><unix time>"
-- KEYS[4] the student's disciplines set
-- KEYS[5] the outbox stream of the scores changes feed
-- KEYS[6] the student's discipline score versions hash: the fields of KEYS[1], and of its deleted halves,
--         with the update time of the stored state in unix seconds
--
-- ARGV[1] the student, ARGV[2] the discipline, ARGV[3] the semester, ARGV[4] the ScoreEvent as JSON,
-- then three per half: its field, its value ("" when it is deleted), its update time in unix seconds.
--
-- Returns the ID of the outbox entry ("" when no half changed), then one string per half, in the
-- order of ARGV: "=" when the half matched the stored state, "<" when it was rejected as older than
-- the stored state, otherwise the stored value it replaced ("" when there was none). The outbox entry
-- holds the event, field "event", and these strings as a JSON array, field "stored", where a rejected
-- half is "=": what the change event is made of.

local absentScoreValue = -999999

local fields = {}
for i = 5, #ARGV, 3 do
    fields[#fields + 1] = ARGV[i]
end
local storedArgs = redis.call('HMGET', KEYS[1], unpack(fields))
local storedVersions = redis.call('HMGET', KEYS[6], unpack(fields))

local result = {}
-- the changes: field and value pairs for one HSET of KEYS[1], the fields to delete for one HDEL
local sets, deletes = {}, {}
-- field and update time pairs, for one HSET of KEYS[6]
local versions = {}
local isRejected = false
local scoreDiff = 0
local lastUpdatedAt, lastUpdatedAtArg

for n, field in ipairs(fields) do
    local value, updatedAtArg = ARGV[3 * n + 3], ARGV[3 * n + 4]

    local storedArg = storedArgs[n]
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

    local updatedAt = tonumber(updatedAtArg)
    -- nil when unknown: a zero time.Time is far below zero
    local version = updatedAt > 0 and updatedAt or nil
    local storedVersion = tonumber(storedVersions[n])
    local isNewer = version ~= nil and (storedVersion == nil or version > storedVersion)

    if isDeleted == storedIsDeleted and newValue == storedValue then
        -- the stored state equals the event: the value matches, or the half is already deleted.
        -- Keep the later time; but start no tombstone for a half that is not stored, so the
        -- deletions of halves that never had a score take no memory
        result[n] = '='
        if isNewer and (storedVersion ~= nil or not isDeleted) then
            versions[#versions + 1] = field
            versions[#versions + 1] = updatedAtArg
        end
    elseif version ~= nil and storedVersion ~= nil and version < storedVersion then
        -- an older state than the stored one: the import of an older copy of the DB, or a reordered read
        result[n] = '<'
        isRejected = true
    else
        result[n] = storedArg or ''
        if isDeleted then
            deletes[#deletes + 1] = field
        else
            sets[#sets + 1] = field
            sets[#sets + 1] = value
        end
        if isNewer then
            versions[#versions + 1] = field
            versions[#versions + 1] = updatedAtArg
        end

        if storedValue ~= absentScoreValue then
            scoreDiff = scoreDiff - storedValue
        end
        if newValue ~= absentScoreValue then
            scoreDiff = scoreDiff + newValue
        end
        if lastUpdatedAt == nil or updatedAt > lastUpdatedAt then
            lastUpdatedAt, lastUpdatedAtArg = updatedAt, updatedAtArg
        end
    end
end

if #versions ~= 0 then
    redis.call('HSET', KEYS[6], unpack(versions))
end

if #sets + #deletes == 0 then
    table.insert(result, 1, '')
    return result
end

local disciplineLastUpdate = ARGV[3] .. lastUpdatedAtArg
local storedDisciplineLastUpdate = redis.call('GET', KEYS[3])
if storedDisciplineLastUpdate == false or disciplineLastUpdate > storedDisciplineLastUpdate then
    redis.call('SET', KEYS[3], disciplineLastUpdate)
end

if #sets ~= 0 then
    redis.call('HSET', KEYS[1], unpack(sets))
end
if #deletes ~= 0 then
    redis.call('HDEL', KEYS[1], unpack(deletes))
end

if scoreDiff ~= 0 then
    -- %.17g keeps every digit of the double: Lua's own number to string conversion keeps 14
    redis.call('ZINCRBY', KEYS[2], string.format('%.17g', scoreDiff), ARGV[1])
end

redis.call('SADD', KEYS[4], ARGV[2])

-- the outbox keeps the strings of the old script: a rejected half is one that did not change
local stored = result
if isRejected then
    stored = {}
    for n, storedString in ipairs(result) do
        stored[n] = storedString == '<' and '=' or storedString
    end
end
local outboxId = redis.call('XADD', KEYS[5], '*', 'event', ARGV[4], 'stored', cjson.encode(stored))
table.insert(result, 1, outboxId)
return result
