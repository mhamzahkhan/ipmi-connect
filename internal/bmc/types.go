package bmc

// TargetType identifies the BMC vendor
type TargetType string

const (
	TargetAuto       TargetType = "auto"
	TargetDell       TargetType = "dell"
	TargetSupermicro TargetType = "supermicro"
	TargetAMI        TargetType = "ami"
)

// SessionState holds status and telemetry of an active BMC session
type SessionState struct {
	Host          string     `json:"host"`
	TargetType    TargetType `json:"target_type"`
	Model         string     `json:"model"`
	Firmware      string     `json:"firmware"`
	Connected     bool       `json:"connected"`
	Authenticated bool       `json:"authenticated"`
	PowerState    string     `json:"power_state"`
	ScreenWidth   int        `json:"screen_width"`
	ScreenHeight  int        `json:"screen_height"`
	FPS           int        `json:"fps"`
	// PingMS is the round trip to the BMC in milliseconds; 0 while unknown.
	PingMS       float64 `json:"ping_ms,omitempty"`
	StatusText   string  `json:"status_text"`
	VirtualMedia string  `json:"virtual_media"`
	// Nonempty reasons describe unavailable client actions, not hardware capabilities.
	USBResetUnavailable string `json:"usb_reset_unavailable,omitempty"`
	SoftOffUnavailable  string `json:"soft_off_unavailable,omitempty"`
}

// PowerAction represents a chassis power command
type PowerAction string

const (
	PowerOn      PowerAction = "power_on"
	PowerOff     PowerAction = "power_off"
	PowerReset   PowerAction = "power_reset"
	PowerCycle   PowerAction = "power_cycle"
	PowerSoftOff PowerAction = "power_soft_off"
)
