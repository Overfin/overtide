package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/overfin/overtide/internal/adding"
	"github.com/overfin/overtide/internal/applog"
	"github.com/overfin/overtide/internal/blocked"
	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/httpui"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/product"
	"github.com/overfin/overtide/internal/store"
	"github.com/overfin/overtide/internal/tasks"
)

const (
	databasePath              = "/config/state/inventory.db"
	logDirectory              = "/config/log"
	logRetentionDays          = 10
	fileReconcileInterval     = 12 * time.Hour
	enrichmentRemovalCooldown = 30 * time.Minute
)

func main() {
	configPath := flag.String("config", "/config/config.json", "path to config file")
	flag.Parse()
	applicationLog, err := applog.OpenDaily(logDirectory, "overtide", logRetentionDays, time.Now)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Overtide cannot start without its persistent application log: %v\n", err)
		os.Exit(1)
	}
	defer applicationLog.Close()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	log.SetOutput(io.MultiWriter(os.Stdout, applicationLog))
	log.Printf("[app] starting %s %s", product.Name, product.Version)

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("[app] config: %v", err)
	}

	db, err := store.Open(databasePath)
	if err != nil {
		log.Fatalf("[app] database: %v", err)
	}
	defer db.Close()
	inv := inventory.New(cfg, db)
	inv.SetConfigPath(*configPath)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go func() {
		select {
		case loggingError := <-applicationLog.Errors():
			fmt.Fprintf(os.Stderr, "Overtide is stopping because its mandatory application log failed: %v\n", loggingError)
			cancel()
		case <-ctx.Done():
		}
	}()

	maintenanceClaim := tasks.ResourceClaim{Resource: "owner-filesystem-mutation", Mode: tasks.ClaimShared}
	publicationClaim := tasks.ResourceClaim{Resource: "inventory-publication", Mode: tasks.ClaimExclusive}
	retryPolicy := tasks.RetryPolicy{MaxAttempts: 3, InitialDelay: time.Minute, MaxDelay: 15 * time.Minute}
	retryable := func(runner tasks.Runner) tasks.Runner {
		return func(ctx context.Context) error { return tasks.Retryable(runner(ctx)) }
	}
	fullScanAttachCompatible := func(active []tasks.TriggerKind, requested tasks.TriggerKind) bool {
		if requested == tasks.TriggerWorkflow {
			return true
		}
		for _, kind := range active {
			if kind != tasks.TriggerWorkflow {
				return true
			}
		}
		return false
	}
	taskManager, err := tasks.NewPersistent(db,
		tasks.Definition{ID: "inventory", Name: "Base inventory", Description: "Refresh Radarr, Sonarr, qBittorrent and import provenance.", Interval: cfg.RefreshInterval, Preflight: retryable(inv.ValidateRefresh), AttachCompatible: fullScanAttachCompatible, Runner: retryable(func(ctx context.Context) error {
			var err error
			if tasks.TriggeredOnlyBy(ctx, tasks.TriggerWorkflow) {
				err = inv.RefreshAfterMutation(ctx)
			} else {
				err = inv.Refresh(ctx)
			}
			return err
		}), Advisory: inv.RefreshAdvisory, Resources: []tasks.ResourceClaim{maintenanceClaim, publicationClaim}, Priority: tasks.PriorityPeriodic, Retry: retryPolicy, Recovery: tasks.RecoveryRetry},
		tasks.Definition{ID: "overfin", Name: "Overfin values", Description: "Ask Overfin the value of each film and season the libraries have: at startup, and before every cleanup plan.", Preflight: retryable(inv.ValidateOverfin), Runner: retryable(inv.RefreshOverfin), Resources: []tasks.ResourceClaim{maintenanceClaim, publicationClaim}, Interruptible: true, InterruptionDelay: enrichmentRemovalCooldown, Priority: tasks.PriorityPeriodic, Retry: retryPolicy, Recovery: tasks.RecoveryRetry},
		tasks.Definition{ID: "files", Name: "File reconciliation", Description: "Scan service storage and reconcile file ownership.", Interval: fileReconcileInterval, Preflight: retryable(inv.ValidateReconciliation), AttachCompatible: fullScanAttachCompatible, Runner: retryable(func(ctx context.Context) error {
			if tasks.TriggeredOnlyBy(ctx, tasks.TriggerWorkflow) {
				return inv.ReconcileFilesAfterMutation(ctx)
			}
			return inv.ReconcileFiles(ctx)
		}), Resources: []tasks.ResourceClaim{maintenanceClaim, publicationClaim}, Priority: tasks.PriorityPeriodic, Retry: retryPolicy, Recovery: tasks.RecoveryRetry},
	)
	if err != nil {
		log.Fatalf("[scheduler] initialization: %v", err)
	}
	// Adding: one run every 5 minutes reads Radarr and Sonarr, watches what
	// Overtide added, tells Overfin what became of the wishes, and adds the
	// next titles. It never moves or deletes files itself (removing a series
	// that never completed goes through Sonarr), so it holds no claim on the
	// files: a removal never waits for it.
	adder := adding.New(inv)
	adder.Room = adding.DiskRoom(inv.Room)
	// Blocked imports: every 5 minutes, what Radarr and Sonarr blocked in
	// their queues is settled when it can be. Importing holds the files
	// (LockFiles) for that call only.
	settler := blocked.New(inv)
	if err := taskManager.Register(tasks.Definition{ID: "imports", Name: "Blocked imports", Description: "Settle the downloads Radarr and Sonarr blocked: import the files that settle, leave the rest for you.", Interval: blocked.RunEvery, Runner: settler.Run, Resources: []tasks.ResourceClaim{{Resource: "imports", Mode: tasks.ClaimExclusive}}, Priority: tasks.PriorityPeriodic}); err != nil {
		log.Fatalf("[scheduler] imports registration: %v", err)
	}
	if err := taskManager.Register(tasks.Definition{ID: "adding", Name: "Adding", Description: "Watch what Overtide added, tell Overfin what became of the wishes, and add the next titles.", Interval: adding.RunEvery, Runner: adder.Run, Resources: []tasks.ResourceClaim{{Resource: "adding", Mode: tasks.ClaimExclusive}}, Priority: tasks.PriorityPeriodic}); err != nil {
		log.Fatalf("[scheduler] adding registration: %v", err)
	}
	if err := taskManager.RegisterWorkflow(tasks.WorkflowDefinition{ID: "inventory-and-files-consistency", Name: "Inventory and files consistency", Description: "Restore authoritative inventory and file topology after a mutation (a removal, or a service being added/edited/removed).", Steps: []string{"inventory", "files"}}); err != nil {
		log.Fatalf("[scheduler] workflow registration: %v", err)
	}

	ui, err := httpui.New(inv, taskManager)
	if err != nil {
		log.Fatalf("[http] initialize UI: %v", err)
	}
	ui.SetAdding(adder)
	ui.SetImports(settler)
	ui.Start(ctx)
	go taskManager.Start(ctx)
	go sampleDisks(ctx, inv, db)
	go checkServices(ctx, inv)
	go func() {
		inventoryTrigger, triggerErr := taskManager.Submit(tasks.Request{TaskID: "inventory", Kind: tasks.TriggerStartup, Priority: tasks.PriorityManual, Durable: false, Cause: "Application startup"})
		if triggerErr != nil {
			log.Printf("[scheduler] initial base inventory could not be submitted: %v", triggerErr)
			return
		}
		if _, err := taskManager.Await(ctx, inventoryTrigger.TriggerID); err != nil {
			log.Printf("[inventory] initial base inventory failed: %v", err)
		}
		if !inv.WaitForBase(ctx) {
			return
		}
		// File topology is independent of Overfin's scores and runs alongside them.
		_, _ = taskManager.Submit(tasks.Request{TaskID: "files", Kind: tasks.TriggerStartup, Priority: tasks.PriorityManual, Durable: false, Cause: "Application startup"})
		// Overfin's scores are read again at once: a restart may follow a
		// long gap.
		_, _ = taskManager.Submit(tasks.Request{TaskID: "overfin", Kind: tasks.TriggerStartup, Priority: tasks.PriorityManual, Durable: false, Cause: "Application startup"})
		// Adding starts from the inventory just read: suggestions first,
		// then a run.
		for _, id := range []string{"adding-overfin", "adding"} {
			_, _ = taskManager.Submit(tasks.Request{TaskID: id, Kind: tasks.TriggerStartup, Priority: tasks.PriorityManual, Durable: false, Cause: "Application startup"})
		}
	}()

	runError := httpui.Run(ctx, cfg.Server.Listen, ui.Handler())
	cancel()
	<-taskManager.Done()
	if loggingError := applicationLog.Err(); loggingError != nil {
		fmt.Fprintf(os.Stderr, "Overtide terminated after mandatory application log failure: %v\n", loggingError)
		os.Exit(1)
	}
	if runError != nil {
		log.Fatalf("[http] server: %v", runError)
	}
}

// sampleDisks keeps each disk's use once an hour, the day's last staying,
// for the Statistics page's chart of disk use over time.
func sampleDisks(ctx context.Context, inv *inventory.Service, db *store.Store) {
	// The disks are known once the first inventory is done.
	if !inv.WaitForBase(ctx) {
		return
	}
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		for _, device := range inv.StorageDevices() {
			if !device.Available || device.TotalBytes == 0 {
				continue
			}
			sample := store.DiskSample{Day: store.Today(time.Now()), Device: device.RepresentativePath,
				UsedBytes: int64(device.UsedBytes), ServicesBytes: int64(device.OvertideUsedBytes()), TotalBytes: int64(device.TotalBytes)}
			if err := db.KeepDiskSample(sample); err != nil {
				log.Printf("[statistics] a disk's use: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// checkServices asks each service its own state (version, failing health
// checks) at start and every 5 minutes, for the Services page and Home.
func checkServices(ctx context.Context, inv *inventory.Service) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		inv.CheckHealth(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
