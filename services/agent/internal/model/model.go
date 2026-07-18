package model

type BuildInfo struct {
	Version         string `json:"version"`
	Commit          string `json:"commit"`
	ProtocolVersion int    `json:"protocolVersion"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
}

type SelfDevice struct {
	ID          string `json:"id"`
	OwnerName   string `json:"ownerName"`
	Hostname    string `json:"hostname"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"publicKey,omitempty"`
	PairingPIN  string `json:"pairingPin"`
}

type Device struct {
	ID           string   `json:"id"`
	OwnerName    string   `json:"ownerName"`
	Hostname     string   `json:"hostname"`
	IP           string   `json:"ip"`
	Address      string   `json:"address"`
	Fingerprint  string   `json:"fingerprint"`
	PublicKey    string   `json:"publicKey,omitempty"`
	CatalogToken string   `json:"-"`
	Status       string   `json:"status"`
	Access       string   `json:"access"`
	PrinterIDs   []string `json:"printerIds"`
	LastSeen     string   `json:"lastSeen"`
}

type Printer struct {
	ID           string   `json:"id"`
	SystemName   string   `json:"systemName"`
	DisplayName  string   `json:"displayName"`
	HostDeviceID string   `json:"hostDeviceId"`
	HostName     string   `json:"hostName"`
	OwnerName    string   `json:"ownerName"`
	Address      string   `json:"address"`
	IPPURI       string   `json:"-"`
	RemoteToken  string   `json:"-"`
	CanInstall   bool     `json:"canInstall"`
	Source       string   `json:"source"`
	Status       string   `json:"status"`
	Shared       bool     `json:"shared"`
	Capabilities []string `json:"capabilities"`
	UpdatedAt    string   `json:"updatedAt"`
}

type Job struct {
	ID            string `json:"id"`
	PrinterID     string `json:"printerId"`
	PrinterName   string `json:"printerName"`
	OwnerDeviceID string `json:"ownerDeviceId"`
	OwnerName     string `json:"ownerName"`
	DocumentName  string `json:"documentName"`
	FilePath      string `json:"-"`
	NativeJobID   string `json:"-"`
	Status        string `json:"status"`
	Position      int    `json:"position"`
	Pages         int    `json:"pages"`
	Copies        int    `json:"copies"`
	SubmittedAt   string `json:"submittedAt"`
	UpdatedAt     string `json:"updatedAt"`
	Error         string `json:"error,omitempty"`
}

type NetworkStatus struct {
	Access          string   `json:"access"`
	HostAccess      string   `json:"hostAccess"`
	ClientAccess    string   `json:"clientAccess"`
	Permission      string   `json:"permission"`
	Discovery       string   `json:"discovery"`
	Listener        string   `json:"listener"`
	Firewall        string   `json:"firewall"`
	NetworkProfile  string   `json:"networkProfile"`
	Message         string   `json:"message"`
	ServiceType     string   `json:"serviceType"`
	LANPort         int      `json:"lanPort"`
	Addresses       []string `json:"addresses"`
	LastCheckedAt   string   `json:"lastCheckedAt"`
	LastPeerSeenAt  string   `json:"lastPeerSeenAt,omitempty"`
	SettingsAction  bool     `json:"settingsAction"`
	PermissionBasis string   `json:"permissionBasis"`
}

type State struct {
	Self     SelfDevice    `json:"self"`
	Build    BuildInfo     `json:"build"`
	Printers []Printer     `json:"printers"`
	Devices  []Device      `json:"devices"`
	Jobs     []Job         `json:"jobs"`
	Network  NetworkStatus `json:"network"`
}
