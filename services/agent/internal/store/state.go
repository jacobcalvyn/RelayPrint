package store

import (
	"encoding/json"
	"sort"
	"time"

	"relayprint/services/agent/internal/model"
)

func (s *Store) State(self model.SelfDevice) (model.State, error) {
	printers, err := s.printers()
	if err != nil {
		return model.State{}, err
	}
	devices, err := s.devicesAt(time.Now().UTC())
	if err != nil {
		return model.State{}, err
	}
	jobs, err := s.jobs()
	if err != nil {
		return model.State{}, err
	}
	return model.State{Self: self, Printers: printers, Devices: devices, Jobs: jobs}, nil
}

func (s *Store) printers() ([]model.Printer, error) {
	rows, err := s.db.Query(`SELECT id, system_name, display_name, host_device_id, host_name, owner_name, address, ipp_uri, remote_token, source, status, shared, is_default, capabilities, print_profile, updated_at FROM printers ORDER BY source, display_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []model.Printer{}
	for rows.Next() {
		var p model.Printer
		var caps string
		var profile string
		var legacyDefault bool
		if err := rows.Scan(&p.ID, &p.SystemName, &p.DisplayName, &p.HostDeviceID, &p.HostName, &p.OwnerName, &p.Address, &p.IPPURI, &p.RemoteToken, &p.Source, &p.Status, &p.Shared, &legacyDefault, &caps, &profile, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.RemoteToken, err = s.openSecret(p.RemoteToken)
		if err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(caps), &p.Capabilities)
		_ = json.Unmarshal([]byte(profile), &p.PrintProfile)
		if p.Capabilities == nil {
			p.Capabilities = []string{}
		}
		p.CanInstall = p.IPPURI != "" && p.RemoteToken != ""
		items = append(items, p)
	}
	return items, rows.Err()
}

func (s *Store) devices() ([]model.Device, error) {
	return s.devicesAt(time.Now().UTC())
}

func (s *Store) devicesAt(now time.Time) ([]model.Device, error) {
	rows, err := s.db.Query(`SELECT id, owner_name, hostname, ip, address, fingerprint, public_key, catalog_token, status, access, printer_ids, last_seen FROM devices ORDER BY status DESC, owner_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []model.Device{}
	for rows.Next() {
		var d model.Device
		var ids string
		if err := rows.Scan(&d.ID, &d.OwnerName, &d.Hostname, &d.IP, &d.Address, &d.Fingerprint, &d.PublicKey, &d.CatalogToken, &d.Status, &d.Access, &ids, &d.LastSeen); err != nil {
			return nil, err
		}
		d.CatalogToken, err = s.openSecret(d.CatalogToken)
		if err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ids), &d.PrinterIDs)
		if d.PrinterIDs == nil {
			d.PrinterIDs = []string{}
		}
		lastSeen, parseErr := time.Parse(time.RFC3339, d.LastSeen)
		recent := parseErr == nil && now.Sub(lastSeen) <= deviceOnlineTTL
		if !recent && d.Status != "reconnect_required" {
			d.Status = "offline"
			if d.Access == "discovered" {
				continue
			}
		}
		items = append(items, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Status != items[j].Status {
			return items[i].Status == "online"
		}
		return items[i].OwnerName < items[j].OwnerName
	})
	return items, nil
}

func (s *Store) jobs() ([]model.Job, error) {
	rows, err := s.db.Query(`SELECT id, printer_id, printer_name, owner_device_id, owner_name, document_name, native_job_id, status, position, pages, copies, submitted_at, updated_at, error FROM jobs ORDER BY submitted_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []model.Job{}
	for rows.Next() {
		var j model.Job
		if err := rows.Scan(&j.ID, &j.PrinterID, &j.PrinterName, &j.OwnerDeviceID, &j.OwnerName, &j.DocumentName, &j.NativeJobID, &j.Status, &j.Position, &j.Pages, &j.Copies, &j.SubmittedAt, &j.UpdatedAt, &j.Error); err != nil {
			return nil, err
		}
		items = append(items, j)
	}
	return items, rows.Err()
}

func (s *Store) SeedDemo(self model.SelfDevice) error {
	state, err := s.State(self)
	if err != nil {
		return err
	}
	if len(state.Printers) > 0 || len(state.Devices) > 0 {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	printers := []model.Printer{
		{ID: "local_canon_g3010", SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready", Capabilities: []string{"Color", "A4", "Duplex manual"}},
		{ID: "local_epson_l3210", SystemName: "Epson_L3210", DisplayName: "Epson L3210", Status: "ready", Capabilities: []string{"Color", "A4"}},
	}
	if err := s.ReplaceLocalPrinters(self, printers); err != nil {
		return err
	}
	if err := s.SetPrinterShared("local_canon_g3010", true); err != nil {
		return err
	}
	remotePrinters := []model.Printer{
		{ID: "remote_brother", SystemName: "Brother_HL_L2360D", DisplayName: "Brother HL-L2360D", HostDeviceID: "dev_finance", HostName: "PC-FINANCE-01", OwnerName: "Finance", Address: "192.168.1.42", Source: "remote", Status: "busy", Shared: true, Capabilities: []string{"Mono", "A4", "Duplex"}, UpdatedAt: now},
	}
	for _, p := range remotePrinters {
		caps, _ := json.Marshal(p.Capabilities)
		_, err = s.db.Exec(`INSERT OR REPLACE INTO printers(id, system_name, display_name, host_device_id, host_name, owner_name, address, source, status, shared, is_default, capabilities, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, 'remote', ?, 1, 0, ?, ?)`, p.ID, p.SystemName, p.DisplayName, p.HostDeviceID, p.HostName, p.OwnerName, p.Address, p.Status, string(caps), now)
		if err != nil {
			return err
		}
	}
	devices := []model.Device{
		{ID: "dev_finance", OwnerName: "Finance", Hostname: "PC-FINANCE-01", IP: "192.168.1.42", Address: "https://192.168.1.42:53843", Fingerprint: "C4:8A:17:29:53:11", Status: "online", Access: "allowed", PrinterIDs: []string{"remote_brother"}, LastSeen: now},
		{ID: "dev_admin", OwnerName: "Admin", Hostname: "MAC-ADMIN", IP: "192.168.1.31", Address: "https://192.168.1.31:53843", Fingerprint: "8B:20:94:6D:10:72", Status: "online", Access: "discovered", PrinterIDs: []string{}, LastSeen: now},
	}
	for _, d := range devices {
		if err := s.UpsertDevice(d); err != nil {
			return err
		}
	}
	jobs := []model.Job{
		{ID: "job_demo_1", PrinterID: "remote_brother", PrinterName: "Brother HL-L2360D", OwnerDeviceID: self.ID, OwnerName: self.OwnerName, DocumentName: "Shipping-labels.pdf", Status: "printing", Pages: 12, Copies: 1},
		{ID: "job_demo_2", PrinterID: "local_canon_g3010", PrinterName: "Canon G3010", OwnerDeviceID: "dev_finance", OwnerName: "Finance", DocumentName: "Monthly-report.pdf", Status: "queued", Pages: 8, Copies: 2},
	}
	for _, j := range jobs {
		if err := s.CreateJob(j); err != nil {
			return err
		}
	}
	return nil
}
