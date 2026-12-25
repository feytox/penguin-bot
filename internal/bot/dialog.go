package bot

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	dialogTTL = 10 * time.Minute
	skipInput = "-"
)

type validationError struct {
	msg string
}

func (e *validationError) Error() string {
	return e.msg
}

func invalidInput(msg string) error {
	return &validationError{msg: msg}
}

type dialogStep struct {
	prompt      string
	placeholder string
	optional    bool
	secret      bool
	accept      func(v string) error
}

type dialog struct {
	steps   []dialogStep
	finish  func(ctx context.Context) (dialogResult, error)
	index   int
	expires time.Time
}

type dialogResult struct {
	notice    string
	showView  func(ctx context.Context) (string, any, error)
	nextSteps *dialog
}

type dialogReply struct {
	deleteInput bool
	notice      string
	nextPrompt  *dialogStep
	result      *dialogResult
}

type dialogStore struct {
	mu     sync.Mutex
	active map[int64]*dialog
	busy   map[int64]bool
	now    func() time.Time
}

func newDialogStore(now func() time.Time) *dialogStore {
	if now == nil {
		now = time.Now
	}

	return &dialogStore{
		active: make(map[int64]*dialog),
		busy:   make(map[int64]bool),
		now:    now,
	}
}

func (ds *dialogStore) start(userID int64, d *dialog) dialogStep {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	ds.sweepLocked()

	d.index = 0
	d.expires = ds.now().Add(dialogTTL)
	ds.active[userID] = d

	return d.steps[0]
}

func (ds *dialogStore) has(userID int64) bool {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	d, ok := ds.active[userID]

	return ok && ds.now().Before(d.expires)
}

func (ds *dialogStore) cancel(userID int64) bool {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	d, ok := ds.active[userID]
	delete(ds.active, userID)

	return ok && ds.now().Before(d.expires)
}

func (ds *dialogStore) answer(ctx context.Context, userID int64, raw string) (dialogReply, bool, error) {
	d, ok := ds.take(userID)
	if !ok {
		return dialogReply{}, false, nil
	}

	reply, done, err := d.answer(ctx, strings.TrimSpace(raw))
	ds.release(userID, d, done || err != nil)

	return reply, true, err
}

func (ds *dialogStore) take(userID int64) (*dialog, bool) {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	d, ok := ds.active[userID]
	if !ok || ds.busy[userID] {
		return nil, false
	}

	if ds.now().After(d.expires) {
		delete(ds.active, userID)

		return nil, false
	}

	ds.busy[userID] = true

	return d, true
}

func (ds *dialogStore) release(userID int64, d *dialog, done bool) {
	ds.mu.Lock()
	defer ds.mu.Unlock()

	delete(ds.busy, userID)

	if ds.active[userID] != d {
		return
	}

	if done {
		delete(ds.active, userID)

		return
	}

	d.expires = ds.now().Add(dialogTTL)
}

func (ds *dialogStore) sweepLocked() {
	now := ds.now()

	for id, d := range ds.active {
		if now.After(d.expires) && !ds.busy[id] {
			delete(ds.active, id)
		}
	}
}

func (d *dialog) answer(ctx context.Context, text string) (dialogReply, bool, error) {
	cur := d.steps[d.index]
	reply := dialogReply{deleteInput: cur.secret}

	if text == "" {
		reply.notice = "Нужен текстовый ответ."
		reply.nextPrompt = &d.steps[d.index]

		return reply, false, nil
	}

	if cur.optional && text == skipInput {
		text = ""
	}

	if err := cur.accept(text); err != nil {
		return d.retry(reply, err)
	}

	if d.index+1 < len(d.steps) {
		d.index++
		reply.nextPrompt = &d.steps[d.index]

		return reply, false, nil
	}

	res, err := d.finish(ctx)
	if err != nil {
		return d.retry(reply, err)
	}

	reply.notice = res.notice
	reply.result = &res

	return reply, true, nil
}

func (d *dialog) retry(reply dialogReply, err error) (dialogReply, bool, error) {
	if verr, ok := errors.AsType[*validationError](err); ok {
		reply.notice = verr.msg
		reply.nextPrompt = &d.steps[d.index]

		return reply, false, nil
	}

	return reply, true, err
}
