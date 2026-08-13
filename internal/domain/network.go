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
}

type NetworkAttachment struct {
	NetworkID          string
	Bridge             string
	Tap                string
	MTU                int
	AllowEgress        bool
	EgressSocket       string
	EgressPIDFile      string
	NamespacePID       int
	NamespaceHolderPID int
	TapFile            *os.File
	NamespaceFile      *os.File
}
