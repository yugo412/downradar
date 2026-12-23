package failures

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisOptions names the threshold and how long a streak survives without
// another failed poll. An empty Prefix uses the one the application shares.
type RedisOptions struct {
	Threshold int
	TTL       time.Duration
	Prefix    string
}

// Redis keeps the streak in the shared store, so it survives an api restart and
// is the same count for every instance that polls.
type Redis struct {
	client    redis.UniversalClient
	threshold int
	ttl       time.Duration
	prefix    string
}

// failureScript counts one failure, refreshes the streak's life and claims the
// notice the first time the threshold is crossed. The claim lives beside the
// count so a continued failure does not write one notice per poll.
const failureScript = `
local streak = redis.call('INCR', KEYS[1])
redis.call('EXPIRE', KEYS[1], ARGV[2])
redis.call('EXPIRE', KEYS[2], ARGV[2])
local notify = 0
if streak >= tonumber(ARGV[1]) and redis.call('SET', KEYS[2], '1', 'NX', 'EX', ARGV[2]) then
  notify = 1
end
return {streak, notify}
`

func NewRedis(client redis.UniversalClient, opts RedisOptions) *Redis {
	threshold, ttl := normalise(opts.Threshold, opts.TTL)
	prefix := opts.Prefix
	if prefix == "" {
		prefix = "downradar:poll-failures:"
	}
	return &Redis{
		client:    client,
		threshold: threshold,
		ttl:       ttl,
		prefix:    prefix,
	}
}

func (r *Redis) Failure(ctx context.Context, serviceID int64) (Result, error) {
	values, err := r.client.Eval(ctx, failureScript,
		[]string{r.counterKey(serviceID), r.noticeKey(serviceID)},
		r.threshold, r.ttlSeconds()).Int64Slice()
	if err != nil {
		return Result{}, err
	}
	if len(values) != 2 {
		return Result{}, errors.New("failures: unexpected redis reply")
	}
	return Result{Streak: int(values[0]), Notify: values[1] == 1}, nil
}

func (r *Redis) Success(ctx context.Context, serviceID int64) error {
	return r.client.Del(ctx, r.counterKey(serviceID), r.noticeKey(serviceID)).Err()
}

func (r *Redis) Release(ctx context.Context, serviceID int64) error {
	return r.client.Del(ctx, r.noticeKey(serviceID)).Err()
}

func (r *Redis) counterKey(serviceID int64) string {
	return r.prefix + strconv.FormatInt(serviceID, 10)
}

func (r *Redis) noticeKey(serviceID int64) string {
	return r.prefix + "notified:" + strconv.FormatInt(serviceID, 10)
}

func (r *Redis) ttlSeconds() int {
	seconds := int(r.ttl / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return seconds
}
