//go:build windows

package service

import (
	"context"
	"time"

	"github.com/1dustindavis/gorilla/pkg/gorillalog"
)

type catalogRefreshStatus string

const (
	catalogRefreshIdle    catalogRefreshStatus = "Idle"
	catalogRefreshQueued  catalogRefreshStatus = "Queued"
	catalogRefreshRunning catalogRefreshStatus = "Running"
	catalogRefreshFailed  catalogRefreshStatus = "Failed"
)

type catalogRefreshState struct {
	Status         catalogRefreshStatus
	RequestedAtUTC time.Time
	CompletedAtUTC time.Time
	LastError      string
}

func (sr *serviceRunner) requestCatalogRefresh() {
	now := time.Now().UTC()
	sr.catalogRefreshMu.Lock()
	if sr.catalogRefresh.Status == catalogRefreshQueued || sr.catalogRefresh.Status == catalogRefreshRunning {
		sr.catalogRefreshMu.Unlock()
		gorillalog.Debug("catalog refresh coalesced")
		return
	}
	sr.catalogRefresh.Status = catalogRefreshQueued
	sr.catalogRefresh.RequestedAtUTC = now
	sr.catalogRefresh.CompletedAtUTC = time.Time{}
	sr.catalogRefresh.LastError = ""
	sr.catalogRefreshMu.Unlock()

	select {
	case sr.catalogSignal <- struct{}{}:
		gorillalog.Debug("catalog refresh requested")
	default:
		gorillalog.Debug("catalog refresh coalesced")
	}
}

func (sr *serviceRunner) catalogRefreshWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-sr.catalogSignal:
		}

		sr.refreshCatalog(ctx)
	}
}

func (sr *serviceRunner) refreshCatalog(ctx context.Context) {
	sr.execMutex.Lock()
	defer sr.execMutex.Unlock()

	sr.catalogRefreshMu.Lock()
	if ctx.Err() != nil || sr.catalogRefresh.Status != catalogRefreshQueued {
		sr.catalogRefreshMu.Unlock()
		return
	}
	requestedAt := sr.catalogRefresh.RequestedAtUTC
	sr.catalogRefresh.Status = catalogRefreshRunning
	sr.catalogRefreshMu.Unlock()

	releaseExecution, err := sr.acquireExecutionLock(sr.cfg.AppDataPath)
	if err == nil {
		defer releaseExecution()
		err = sr.regenerateCatalogSnapshot(requestedAt)
	}
	if err != nil {
		gorillalog.Warn("catalog projection failed:", "trigger=", catalogSnapshotBackgroundRefresh, "error=", err)
	}

	sr.catalogRefreshMu.Lock()
	defer sr.catalogRefreshMu.Unlock()
	sr.catalogRefresh.CompletedAtUTC = time.Now().UTC()
	if err != nil {
		sr.catalogRefresh.Status = catalogRefreshFailed
		sr.catalogRefresh.LastError = err.Error()
	} else {
		sr.catalogRefresh.Status = catalogRefreshIdle
		sr.catalogRefresh.LastError = ""
	}
}

func (sr *serviceRunner) regenerateCatalogSnapshot(requestedAt time.Time) (err error) {
	defer func() {
		if recover() != nil {
			err = logServicePanic("App Catalog refresh")
		}
	}()

	if snapshot, ok := sr.currentCatalogSnapshot(); ok && !snapshot.GeneratedAtUTC.Before(requestedAt) {
		gorillalog.Debug("catalog refresh satisfied by managed-run publication")
		return nil
	}

	details, err := getOptionalItemDetails(sr.cfg)
	if err != nil {
		return err
	}
	if err := sr.publishCatalogSnapshot(details, sr.cfg, catalogSnapshotBackgroundRefresh); err != nil {
		// A usable in-memory publication still satisfies the request even if
		// its persistence failed. A failure before publication remains visible.
		if snapshot, ok := sr.currentCatalogSnapshot(); !ok || snapshot.GeneratedAtUTC.Before(requestedAt) {
			return err
		}
	}
	return nil
}

func (sr *serviceRunner) noteCatalogPublication(generatedAt time.Time) {
	sr.catalogRefreshMu.Lock()
	defer sr.catalogRefreshMu.Unlock()
	if sr.catalogRefresh.Status == catalogRefreshQueued && !generatedAt.Before(sr.catalogRefresh.RequestedAtUTC) {
		sr.catalogRefresh.Status = catalogRefreshIdle
		sr.catalogRefresh.CompletedAtUTC = generatedAt
		sr.catalogRefresh.LastError = ""
		gorillalog.Debug("catalog refresh satisfied by managed-run publication")
	}
}
