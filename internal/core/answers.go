package core

// The helper's answers that aren't one of core's own types already: what each op sends the dashboard, as JSON.

// EnvVar is one key and value of an app's env.
type EnvVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// EnvView is an app's env for one scope (envGet): its variables, the sites running now and the sites it affects,
// and every scope and site there is to pick.
type EnvView struct {
	Vars     []EnvVar `json:"vars"`
	Running  []string `json:"running"`
	Affected []string `json:"affected"`
	Scope    string   `json:"scope"`
	Scopes   []string `json:"scopes"`
	Sites    []string `json:"sites"`
}

// NotFoundPage is the catch-all page (notFoundGet): its HTML, whether it's been changed, and the largest it may be.
type NotFoundPage struct {
	HTML   string `json:"html"`
	Custom bool   `json:"custom"`
	Max    int    `json:"max"`
}

// InstructionsView is an app's setup instructions without a token (instructions), its repo and its sites.
type InstructionsView struct {
	Text  string   `json:"text"`
	Repo  string   `json:"repo"`
	Sites []string `json:"sites"`
}

// StoreImageData is a store app's icon or screenshot (storeImage): its content type and bytes.
type StoreImageData struct {
	Type string `json:"type"`
	Data []byte `json:"data"`
}

// BackupSetupDone is what setting up backups printed, and the password it made (backupSetup).
type BackupSetupDone struct {
	Password string `json:"password"`
	Out      string `json:"out"`
}

// Started says a long job has started; its progress is asked for separately.
type Started struct {
	Started bool `json:"started"`
}

// Snapshots are an app's backup snapshots (backupSnapshots).
type Snapshots struct {
	Snapshots []Snapshot `json:"snapshots"`
}

// LinkCodeMade is a new link code (linkCode).
type LinkCodeMade struct {
	Code string `json:"code"`
}

// AuditEntries are the newest of the link audit log (linkAudit).
type AuditEntries struct {
	Entries []AuditEntry `json:"entries"`
}

// LinkCAView is this server's certificate authority at its IP, or "" (linkCA).
type LinkCAView struct {
	CA string `json:"ca"`
}

// AppMovedOut is an app's backup bundle for moving it (appMoveOut), with what the backup printed.
type AppMovedOut struct {
	Bundle AppBundle `json:"bundle"`
	Out    string    `json:"out"`
}

// AppMovedIn is an app restored here from another server (appMoveIn): its new deploy token, what the restore
// printed, and what went wrong after it was in (starting it, say), which doesn't undo the move.
type AppMovedIn struct {
	Token   string `json:"token"`
	Out     string `json:"out"`
	Warning string `json:"warning,omitempty"`
}

// HostKeys are a new server's SSH host keys, to confirm one (serverScan).
type HostKeys struct {
	Keys []HostKey `json:"keys"`
}

// SetupInfo is what setting up a server needs from this one (serverSetupInfo): the dashboard's address and
// whether a saved Cloudflare token can add records under it.
type SetupInfo struct {
	Dashboard  string `json:"dashboard"`
	Cloudflare bool   `json:"cloudflare"`
}

// SetupStatus is the server setup job, if there is one (serverSetupStatus).
type SetupStatus struct {
	Job *SetupJob `json:"job"`
}

// StoreJobList is the store's installs and updates in progress or just done (storeJobs).
type StoreJobList struct {
	Jobs []StoreJob `json:"jobs"`
}

// CatalogAdded is a catalog just added (catalogAdd): its id, name and signing key's fingerprint.
type CatalogAdded struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// TokenListView is an app's tokens (tokenList) and where deploys go.
type TokenListView struct {
	Tokens []TokenInfo `json:"tokens"`
	Base   string      `json:"base"`
}

// TokenMade is a new token (tokenCreate): shown this once.
type TokenMade struct {
	Token string    `json:"token"`
	Info  TokenInfo `json:"info"`
}
