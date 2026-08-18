package network

func BridgeNameForID(id string) string {
	return interfaceName("vmb", id)
}
