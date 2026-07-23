//go:build darwin

package platform

import (
	"bufio"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/store"
)

type cupsSystem struct{}

func newSystem() System { return cupsSystem{} }

func (cupsSystem) ListPrinters(deviceID string) ([]model.Printer, error) {
	out, err := exec.Command("lpstat", "-p").CombinedOutput()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return []model.Printer{}, nil
		}
		return nil, fmt.Errorf("lpstat: %s", strings.TrimSpace(string(out)))
	}
	items := []model.Printer{}
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "printer ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[1]
		if isRelayPrintQueue(name) {
			continue
		}
		status := "ready"
		if strings.Contains(line, "disabled") || strings.Contains(line, "paused") {
			status = "paused"
		}
		items = append(items, model.Printer{
			ID:           store.StablePrinterID(deviceID, name),
			SystemName:   name,
			DisplayName:  strings.ReplaceAll(name, "_", " "),
			Status:       status,
			Capabilities: []string{"System driver"},
			PrintProfile: cupsPrinterProfile(name),
		})
	}
	store.SortPrinters(items)
	return items, scanner.Err()
}

func (cupsSystem) RemoveRemote(systemName string) error {
	if !isRelayPrintQueue(systemName) {
		return errors.New("refusing to remove a printer not installed by RelayPrint")
	}
	out, err := exec.Command("lpadmin", "-x", systemName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("remove remote printer: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (cupsSystem) IsInstalled(systemName string) (bool, error) {
	if systemName == "" {
		return false, nil
	}
	out, err := exec.Command("lpstat", "-p", systemName).CombinedOutput()
	if err == nil {
		return true, nil
	}
	message := strings.ToLower(string(out))
	if strings.Contains(message, "unknown destination") || strings.Contains(message, "invalid destination") || strings.Contains(message, "not found") {
		return false, nil
	}
	return false, fmt.Errorf("query installed printer: %s", strings.TrimSpace(string(out)))
}

func (cupsSystem) OpenPrinterSettings() error {
	return exec.Command("open", "x-apple.systempreferences:com.apple.Print-Scan-Settings.extension").Start()
}

func (cupsSystem) InstallRemote(displayName, ippURI string) (string, error) {
	name := remoteQueueName(displayName, ippURI)
	out, err := exec.Command("lpadmin", "-p", name, "-D", remoteQueueDescription(displayName), "-E", "-v", ippURI, "-m", "everywhere").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("install remote printer: %s", strings.TrimSpace(string(out)))
	}
	return name, nil
}

func (cupsSystem) ReconfigureRemote(systemName, displayName, _ string, ippURI string) error {
	if !isRelayPrintQueue(systemName) {
		return errors.New("refusing to update a printer not installed by RelayPrint")
	}
	out, err := exec.Command("lpadmin", "-p", systemName, "-D", remoteQueueDescription(displayName), "-E", "-v", ippURI).CombinedOutput()
	if err != nil {
		return fmt.Errorf("reconfigure remote printer: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (cupsSystem) Print(systemName, filePath string, copies int, ticket model.PrintTicket) (string, error) {
	out, err := exec.Command("lp", cupsPrintArguments(systemName, filePath, copies, ticket)...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("submit print job: %s", strings.TrimSpace(string(out)))
	}
	return parseCUPSRequestID(string(out)), nil
}

func (cupsSystem) JobStatus(_ string, nativeJobID string) (JobState, error) {
	if nativeJobID == "" {
		return JobState{}, nil
	}
	out, err := exec.Command("lpstat", "-W", "not-completed", "-o", nativeJobID).CombinedOutput()
	if err == nil && strings.Contains(string(out), nativeJobID) {
		return JobState{Status: "printing", Active: true}, nil
	}
	if strings.Contains(strings.ToLower(string(out)), "scheduler is not running") {
		return JobState{}, errors.New("CUPS scheduler is not running")
	}
	return JobState{Status: "completed"}, nil
}

func (cupsSystem) Cancel(_ string, nativeJobID string) error {
	if nativeJobID == "" {
		return errors.New("native job id is required")
	}
	state, statusErr := (cupsSystem{}).JobStatus("", nativeJobID)
	if statusErr != nil {
		return statusErr
	}
	if !state.Active {
		return nil
	}
	out, err := exec.Command("cancel", nativeJobID).CombinedOutput()
	if err != nil {
		return fmt.Errorf("cancel print job: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
