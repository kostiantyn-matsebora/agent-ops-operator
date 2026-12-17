// input-consumer is the queue consumer every runtime pod carries. It claims the
// conversation's next input from the manager, starts it on the harness's run
// API, holds the claim by renewal while the run goes on, and reports how it
// ended. The harness never talks to the manager.
//
// Exit codes: 0 after an idle shutdown or a termination signal, 1 on anything a
// restart must repair, among them a cancel the harness ignored.
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	os.Exit(run())
}

func run() int {
	logger := log.New(os.Stderr, "input-consumer: ", log.LstdFlags)
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		logger.Printf("configuration: %v", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	c := &Consumer{
		mgr: newHTTPManager(cfg), hx: newHTTPHarness(cfg.runAPI),
		clk: realClock{}, set: cfg.settings(), log: logger,
	}
	logger.Printf("convo=%s consumer=%s run-timeout=%s idle=%s", cfg.convo, cfg.consumer, cfg.runTimeout, cfg.idleTTL)
	err = c.Run(ctx)
	if err == nil || errors.Is(err, context.Canceled) {
		return 0
	}
	logger.Printf("exiting: %v", err)
	return 1
}
