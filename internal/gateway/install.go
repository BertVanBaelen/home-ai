package gateway

import (
	"context"
	"errors"
	"os"
	"runtime"
	"time"
)

var (
	errBusy     = errors.New("local runtime busy")
	errAssigned = errors.New("local assignment in use")
	errPlan     = errors.New("installation not confirmed")
	errCurrent  = errors.New("engine already current")
)

type engineState struct {
	Arch       string `json:"arch"`
	CPUs       int    `json:"cpus"`
	Configured bool   `json:"configured"`
	Version    string `json:"version"`
	Build      int64  `json:"build"`
	Size       int64  `json:"size"`
	Busy       bool   `json:"busy"`
	Error      string `json:"error"`
}

func (l *localModels) engineView() engineState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return engineState{l.source.arch, runtime.NumCPU(), len(l.source.public) != 0,
		l.engine.Version, l.engine.Build, l.engine.Size, l.busy, l.engineError}
}

// Only the server retains the signed descriptor and the exact proposed files.
// A second preview supersedes the first. A client cannot supply an artifact.
type installPlan struct {
	ID         string `json:"id"`
	Confirm    string `json:"confirm"`
	Arch       string `json:"arch"`
	Version    string `json:"version"`
	Build      int64  `json:"build"`
	EngineSize int64  `json:"engineSize"`
	Total      int64  `json:"total"`
	previous   engineSpec
	engine     engineSpec
	doc        signedEngine
	model      localModel
	expires    time.Time
}

func (l *localModels) plan(ctx context.Context, id string) (installPlan, error) {
	l.mu.Lock()
	m, e, busy := l.models[id], l.engine, l.busy
	l.mu.Unlock()
	if busy || m.Status == "verifying" || m.Status == "installing" {
		return installPlan{}, errBusy
	}
	if id != "" && (m.ID == "" || m.Status == "installed" && e.Build != 0) {
		return installPlan{}, errPlan
	}
	p := installPlan{ID: id, previous: e, model: m, Arch: l.source.arch, Version: e.Version, Build: e.Build}
	if e.Build == 0 || id == "" {
		next, doc, err := l.source.latest(ctx)
		if err != nil {
			return installPlan{}, err
		}
		if next.Build <= e.Build {
			return installPlan{}, errCurrent
		}
		p.engine, p.doc = next, doc
		p.Version, p.Build, p.EngineSize = next.Version, next.Build, next.Size
	}
	p.Total = p.EngineSize
	if m.Status != "installed" {
		p.Total += m.Size
	}
	p.Confirm, p.expires = randomSecret(), time.Now().Add(10*time.Minute)
	l.mu.Lock()
	l.pending = p
	l.mu.Unlock()
	return p, nil
}

func (l *localModels) install(id, confirm string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.pending
	if l.busy || l.ctx.Err() != nil || confirm == "" || p.Confirm != confirm || p.ID != id ||
		time.Now().After(p.expires) || p.previous != l.engine || p.model != l.models[id] {
		return errPlan
	}
	if err := os.MkdirAll(l.dir, 0700); err != nil {
		return err
	}
	if err := checkSpace(l.dir, p.Total); err != nil {
		return err
	}
	l.pending, l.busy, l.engineError = installPlan{}, true, ""
	weights := id != "" && p.model.Status != "installed"
	if weights {
		l.models[id] = localModel{p.model.modelSpec, "installing"}
	}
	l.jobs.Go(func() {
		var err error
		if p.EngineSize > 0 {
			err = l.installEngine(p.engine, p.doc)
		}
		engineFailed := err != nil
		if !engineFailed && weights {
			err = l.download(l.ctx, p.model.modelSpec)
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		l.busy = false
		if engineFailed {
			l.engineError = modelStatus(err)
			if errors.Is(err, errBusy) {
				l.engineError = "busy"
			}
		}
		if weights {
			l.models[id] = localModel{p.model.modelSpec, modelStatus(err)}
		}
	})
	return nil
}
