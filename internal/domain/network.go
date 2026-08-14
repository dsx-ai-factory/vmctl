package domain

import (
	"os"
	"time"
)

type Network struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Bridge    string    `json:"bridge"`
	MTU       int       `json:"mtu"`
	CreatedAt time.Time `json:"created_at"`
	Stack     string    `json:"stack,omitempty"`
}

type NetworkAttachment struct {
	NICs               []NICAttachment
	AllowEgress        bool
	NamespacePID       int
	NamespaceHolderPID int
	NamespaceFile      *os.File
}

type NICAttachment struct {
	NetworkID string
	Bridge    string
	Tap       string
	MTU       int
	TapFile   *os.File
}
