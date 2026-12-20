package main

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"
)

const (
	// NetCheckInterval is the rate window: each tick reports the transfer
	// averaged over the last minute.
	NetCheckInterval = time.Minute
	// netInterfacePrefix selects the physical interfaces to sum; loopback
	// and virtual interfaces are excluded.
	netInterfacePrefix = "enp"
)

// netCounters holds the cumulative byte counters of one interface.
type netCounters struct {
	rxBytes uint64
	txBytes uint64
}

// readNetCounters sums the rx/tx byte counters of every interface whose name
// starts with netInterfacePrefix, read from /proc/net/dev.
func readNetCounters() (netCounters, error) {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return netCounters{}, fmt.Errorf("error reading /proc/net/dev: %w", err)
	}

	var total netCounters
	for _, line := range strings.Split(string(data), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if !strings.HasPrefix(name, netInterfacePrefix) {
			continue
		}
		// Fields: rx bytes, packets, errs, drop, fifo, frame, compressed,
		// multicast, then the same eight for tx.
		fields := strings.Fields(rest)
		if len(fields) < 16 {
			continue
		}
		var rx, tx uint64
		if _, err := fmt.Sscanf(fields[0]+" "+fields[8], "%d %d", &rx, &tx); err != nil {
			return netCounters{}, fmt.Errorf("error parsing counters of %s: %w", name, err)
		}
		total.rxBytes += rx
		total.txBytes += tx
	}
	return total, nil
}

// reportNetUsage records the in/out transfer rate averaged over the last
// minute as a status in the store.
func reportNetUsage(store *StatusStore) {
	current, err := readNetCounters()
	if err != nil {
		store.RecordError("net", err)
		return
	}

	// Convert bytes to megabits: 1 byte = 8 bits, 1 Mbit = 10^6 bits.
	const bytesToMbits = 8.0 / 1e6
	rxRate := float64(current.rxBytes-prev.rxBytes) * bytesToMbits / NetCheckInterval.Seconds()
	txRate := float64(current.txBytes-prev.txBytes) * bytesToMbits / NetCheckInterval.Seconds()
	prev = current

	store.RecordStatus("Использование сети", fmt.Sprintf("in %.1f Mbit/s, out %.1f Mbit/s", rxRate, txRate))
}

// prev holds the counters from the previous sample; the first tick after
// startup would otherwise report the whole uptime as one minute of traffic.
var prev netCounters

// runNetMonitor periodically reports the network usage to the status store.
func runNetMonitor(store *StatusStore) {
	counters, err := readNetCounters()
	if err != nil {
		log.Printf("Network monitor: %v", err)
		store.RecordError("net", err)
		return
	}
	prev = counters

	ticker := time.NewTicker(NetCheckInterval)
	defer ticker.Stop()
	for range ticker.C {
		reportNetUsage(store)
	}
}
