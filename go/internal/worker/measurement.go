package worker

// This file contains the measurement. configuration.load starts it, and it continues between requests.

import (
	"context"
	"errors"
	"time"

	"deriba/internal/config"
	"deriba/internal/monitor"
	"deriba/internal/recorder"
)

// lockPatience is the time that configuration.load waits for another worker to release the data directory.
// After a restart of the daemon, the previous worker may still be writing its last results.
const lockPatience = 5 * time.Second

type measurement struct {
	configuration *config.Configuration
	monitor       *monitor.Monitor
}

// apply starts to measure the targets of a configuration. Unchanged targets are measured without
// interruption. If apply returns an error, the current measurement continues.
func (server *Server) apply(ctx context.Context, configuration *config.Configuration) *operationError {
	server.measurementMutex.Lock()
	defer server.measurementMutex.Unlock()
	if server.isStopping {
		return stoppingError()
	}
	present := server.measurement
	if present != nil {
		dataDirectory := present.configuration.General.DataDirectory
		if configuration.General.DataDirectory != dataDirectory {
			return newOperationError(KindDataDirectoryChanged,
				"the data directory has changed from %s to %s. Restart the recorder with `deriba stop` and `deriba start` to use the new directory",
				dataDirectory, configuration.General.DataDirectory)
		}
		return server.switchTo(present.monitor, configuration)
	}
	opened, failure := server.openMonitor(ctx, configuration.General.DataDirectory)
	if failure != nil {
		return failure
	}
	failure = server.switchTo(opened, configuration)
	if failure != nil {
		// Ignore the error of Close, because the monitor has not recorded anything.
		_ = opened.Close()
	}
	return failure
}

func (server *Server) openMonitor(ctx context.Context, dataDirectory string) (*monitor.Monitor, *operationError) {
	patience, cancel := context.WithTimeout(ctx, lockPatience)
	defer cancel()
	opened, err := monitor.Open(patience, monitor.Options{
		DataDirectory: dataDirectory,
		RetroVersion:  server.version,
		HelperProgram: server.HelperProgram,
	})
	if errors.Is(err, recorder.ErrLocked) {
		return nil, newOperationError(KindDataDirectoryLocked, "another recorder already uses the data directory %s. "+
			"Stop the other recorder, or select a different directory with datadir in *** General ***", dataDirectory)
	}
	if err != nil {
		return nil, newOperationError(KindDataDirectoryFailed, "%v", err)
	}
	return opened, nil
}

// switchTo passes a configuration to the monitor. The caller must hold measurementMutex.
func (server *Server) switchTo(present *monitor.Monitor, configuration *config.Configuration) *operationError {
	err := present.Switch(monitor.NewPlan(configuration))
	if err != nil {
		return newOperationError(KindConfigurationInvalid, "%v", err)
	}
	server.measurement = &measurement{configuration: configuration, monitor: present}
	return nil
}

// presentMeasurement returns an error before the first configuration.load and after sampling.stop.
func (server *Server) presentMeasurement() (*measurement, *operationError) {
	server.measurementMutex.Lock()
	defer server.measurementMutex.Unlock()
	if server.isStopping {
		return nil, stoppingError()
	}
	if server.measurement == nil {
		return nil, newOperationError(KindConfigurationNotLoaded,
			"the worker has not loaded a configuration. Send configuration.load first")
	}
	return server.measurement, nil
}

func stoppingError() *operationError {
	return newOperationError(KindWorkerStopping, "the worker does not measure anything, because it received a signal to stop")
}

// stopForever ends the measurement and prevents a new one.
func (server *Server) stopForever() error {
	server.measurementMutex.Lock()
	server.isStopping = true
	server.measurementMutex.Unlock()
	return server.stopMeasuring()
}

// stopMeasuring returns after all results are on the disk.
func (server *Server) stopMeasuring() error {
	server.measurementMutex.Lock()
	defer server.measurementMutex.Unlock()
	if server.measurement == nil {
		return nil
	}
	err := server.measurement.monitor.Close()
	server.measurement = nil
	return err
}
