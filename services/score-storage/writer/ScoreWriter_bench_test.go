package writer

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
)

// BenchmarkScoreWriter measures one ScoreWriter.write of a two-half event: its time, its round trips to Redis
// and, on a real Redis, the CPU time that Redis spends on it and the time that the script runs in Redis.
//
//	go test -tags test -run '^$' -bench ScoreWriter ./services/score-storage/writer
//
// runs it on miniredis, in process. Set REDIS_ADDR to measure it against a real Redis,
// where each round trip costs what it costs in production.
func BenchmarkScoreWriter(b *testing.B) {
	ctx := context.Background()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = miniredis.RunT(b).Addr()
	}
	redisClient := redis.NewClient(&redis.Options{Addr: addr})
	counter := &roundTripCounter{}
	redisClient.AddHook(counter)

	scoreWriter := &ScoreWriter{scoresChangesFeedWriter: noopScoresChangesFeedWriter{}}
	scoreWriter.setRedis(redisClient)

	const storedEvents = 10000
	write := func(b *testing.B, i int, value float32, shift time.Duration) {
		if err := scoreWriter.write(benchScoreEvent(i, value, shift)); err != nil {
			b.Fatal(err)
		}
	}
	same := func(int) time.Duration { return 0 }

	scenarios := []struct {
		name string
		// prefill stores the events that the scenario reads back
		prefill bool
		// value is the score of the i-th write
		value func(i int) float32
		// event is the index of the i-th write's event
		event func(i int) int
		// shift is how much later than the stored one the i-th write's halves were updated
		shift func(i int) time.Duration
	}{
		// a lesson score that the projection does not have yet
		{name: "new", value: func(int) float32 { return 4 }, event: func(i int) int { return i }, shift: same},
		// a repeated read, as the secondary importer and a reindex make: nothing changes
		{name: "unchanged", prefill: true, value: func(int) float32 { return 4 }, event: func(i int) int { return i % storedEvents }, shift: same},
		// the same values, updated later: a save that did not change the score, and every half of the first
		// reindex after the update times came to the projection
		{
			name: "unchanged-newer", prefill: true, value: func(int) float32 { return 4 }, event: func(i int) int { return i % storedEvents },
			shift: func(i int) time.Duration { return time.Duration(1+i/storedEvents) * time.Hour },
		},
		// an edit of a stored score: every write changes both halves
		{name: "changed", prefill: true, value: func(i int) float32 { return float32(5 - i/storedEvents%2) }, event: func(i int) int { return i % storedEvents }, shift: same},
		// an edit older than the stored score, as the import of an older copy of the DB brings: every half is stale
		{
			name: "stale", prefill: true, value: func(i int) float32 { return float32(5 - i/storedEvents%2) }, event: func(i int) int { return i % storedEvents },
			shift: func(int) time.Duration { return -time.Hour },
		},
	}

	for _, scenario := range scenarios {
		b.Run(scenario.name, func(b *testing.B) {
			if err := redisClient.FlushDB(ctx).Err(); err != nil {
				b.Fatal(err)
			}
			if scenario.prefill {
				for i := 0; i < storedEvents; i++ {
					write(b, i, 4, 0)
				}
			}

			roundTrips := counter.n.Load()
			redisCpu := redisCpuSeconds(ctx, redisClient)
			scriptCalls, scriptMicroseconds := scriptStats(ctx, redisClient)
			for i := 0; b.Loop(); i++ {
				write(b, scenario.event(i), scenario.value(i), scenario.shift(i))
			}
			b.ReportMetric(float64(counter.n.Load()-roundTrips)/float64(b.N), "roundtrips/op")
			if redisCpu >= 0 {
				b.ReportMetric((redisCpuSeconds(ctx, redisClient)-redisCpu)*1e6/float64(b.N), "redis-cpu-µs/op")
			}
			if calls, microseconds := scriptStats(ctx, redisClient); calls > scriptCalls {
				b.ReportMetric(float64(microseconds-scriptMicroseconds)/float64(calls-scriptCalls), "script-µs/op")
			}
		})
	}
}

// benchScoreEvent is the i-th of distinct (student, lesson) scores, both halves set,
// updated shift later than the i-th of the prefill.
func benchScoreEvent(i int, value float32, shift time.Duration) *events.ScoreEvent {
	updatedAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).Add(time.Duration(i)*time.Second + shift)
	return &events.ScoreEvent{
		ScoreHeader: events.ScoreHeader{
			StudentId:    uint(160000 + i%12000),
			LessonId:     uint(2700000 + i/12000),
			DisciplineId: uint(95000 + i/12000%300),
			Year:         2026,
			Semester:     1,
			SyncedAt:     updatedAt,
			ScoreSource:  events.Secondary,
		},
		Parts: []events.ScorePart{
			{Id: uint(41000000 + 2*i), LessonPart: 1, ScoreValue: events.ScoreValue{Value: value}, UpdatedAt: updatedAt},
			{Id: uint(41000001 + 2*i), LessonPart: 2, ScoreValue: events.ScoreValue{Value: value + 0.5}, UpdatedAt: updatedAt},
		},
	}
}

// redisCpuSeconds is the CPU time that Redis has spent, from INFO cpu, or -1 when Redis does not report it.
func redisCpuSeconds(ctx context.Context, redisClient *redis.Client) float64 {
	info, err := redisClient.Info(ctx, "cpu").Result()
	total := float64(-1)
	for _, line := range strings.Split(info, "\r\n") {
		name, value, found := strings.Cut(line, ":")
		if err == nil && found && (name == "used_cpu_sys" || name == "used_cpu_user") {
			seconds, _ := strconv.ParseFloat(value, 64)
			total = max(total, 0) + seconds
		}
	}
	return total
}

// scriptStats is how many times Redis has run a script by its SHA and the microseconds it spent in them,
// from INFO commandstats: zero on a Redis that does not report them. The time is that of the script alone,
// without the network and the parsing of the command: what the script costs the one thread of Redis.
func scriptStats(ctx context.Context, redisClient *redis.Client) (calls int64, microseconds int64) {
	info, _ := redisClient.Info(ctx, "commandstats").Result()
	for _, line := range strings.Split(info, "\r\n") {
		stats, found := strings.CutPrefix(line, "cmdstat_evalsha:")
		for _, stat := range strings.Split(stats, ",") {
			name, value, _ := strings.Cut(stat, "=")
			if found && name == "calls" {
				calls, _ = strconv.ParseInt(value, 10, 64)
			} else if found && name == "usec" {
				microseconds, _ = strconv.ParseInt(value, 10, 64)
			}
		}
	}
	return
}

// roundTripCounter counts the round trips to Redis: one per command, and one per pipeline or transaction.
type roundTripCounter struct {
	n atomic.Int64
}

func (counter *roundTripCounter) DialHook(next redis.DialHook) redis.DialHook {
	return next
}

func (counter *roundTripCounter) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		counter.n.Add(1)
		return next(ctx, cmd)
	}
}

func (counter *roundTripCounter) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		counter.n.Add(1)
		return next(ctx, cmds)
	}
}

type noopScoresChangesFeedWriter struct{}

func (noopScoresChangesFeedWriter) execute(context.Context) {}

func (noopScoresChangesFeedWriter) addToQueue(events.ScoreChangedEvent, string) {}
