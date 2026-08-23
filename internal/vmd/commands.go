// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import "strings"

var daemonCommands = map[string]struct{}{
	"create": {}, "list": {}, "ls": {}, "clone": {}, "destroy": {},
	"publish": {}, "unpublish": {}, "run": {},
	"start": {}, "stop": {}, "restart": {}, "kill": {}, "freeze": {}, "unfreeze": {},
	"shell": {}, "logs": {}, "health": {}, "inspect": {},
	"build": {}, "image": {}, "images": {}, "network": {}, "stack": {},
}

// UsesDaemon reports whether arguments identify a stateful command whose
// execution belongs to the per-user daemon. Invalid and administrative
// commands stay local so their usage and recovery diagnostics remain
// available when the daemon is not running.
func UsesDaemon(arguments []string) bool {
	for _, argument := range arguments {
		if argument == "--" {
			break
		}
		if argument == "--help" || argument == "-h" {
			return false
		}
	}
	command := rootCommand(arguments)
	_, ok := daemonCommands[command]
	return ok
}

func rootCommand(arguments []string) string {
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		switch {
		case argument == "--state-dir":
			index++
			continue
		case strings.HasPrefix(argument, "--state-dir="):
			continue
		case argument == "--version" || argument == "--help" || argument == "-h":
			continue
		case strings.HasPrefix(argument, "-"):
			continue
		default:
			return argument
		}
	}
	return ""
}
