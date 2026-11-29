package handler

import (
	"sync"
	"time"
)

var (
	loginBan  = new(rateBan)
	reportBan = new(rateBan)
)

type rateBan struct {
	lock     sync.Mutex
	count    int
	expireAt time.Time
}

func (this *rateBan) check(now time.Time, limit int) bool {
	this.lock.Lock()
	defer this.lock.Unlock()
	return limit <= this.count && now.Before(this.expireAt)
}

func (this *rateBan) fail(now time.Time, duration time.Duration) int {
	this.lock.Lock()
	defer this.lock.Unlock()
	if !now.Before(this.expireAt) {
		this.count = 0
	}
	this.count++
	this.expireAt = now.Add(duration)
	return this.count
}

func (this *rateBan) reset() {
	this.lock.Lock()
	defer this.lock.Unlock()
	this.count = 0
	this.expireAt = time.Time{}
}
