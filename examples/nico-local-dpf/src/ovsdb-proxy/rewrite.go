// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

type object map[string]json.RawMessage
type vfLookup func(string) (bool, error)

// Rewrite only the native SFC insertion of a positively identified modeled VF, native uplink, or SF representor.
// Deletion, UUID-based updates, MTU, options, and all other tables remain native.
// RawMessage preserves unknown fields and numbers (including large RPC IDs).
func rewrite(message json.RawMessage, modeled vfLookup) (json.RawMessage, error) {
	var request object
	if err := json.Unmarshal(message, &request); err != nil {
		return nil, protocolError(err)
	}
	if string(request["method"]) != `"transact"` {
		return message, nil
	}
	var params []json.RawMessage
	if err := json.Unmarshal(request["params"], &params); err != nil {
		return nil, protocolError(err)
	}
	if len(params) == 0 || string(params[0]) != `"Open_vSwitch"` {
		return message, nil
	}
	changed := false
	for i := 1; i < len(params); i++ {
		var op object
		if err := json.Unmarshal(params[i], &op); err != nil {
			return nil, protocolError(err)
		}
		if string(op["op"]) != `"insert"` || string(op["table"]) != `"Interface"` {
			continue
		}
		var row object
		if err := json.Unmarshal(op["row"], &row); err != nil {
			return nil, protocolError(err)
		}
		if string(row["type"]) != `"dpdk"` {
			continue
		}
		var name string
		if err := json.Unmarshal(row["name"], &name); err != nil {
			return nil, protocolError(err)
		}
		owned, err := modeled(name)
		if err != nil {
			return nil, err
		}
		if !owned {
			continue
		}
		row["type"] = json.RawMessage(`"system"`)
		if name == "p0" || name == "p1" || sfName.MatchString(name) {
			row["options"] = json.RawMessage(`["map",[]]`)
		}
		op["row"], err = json.Marshal(row)
		if err != nil {
			return nil, protocolError(err)
		}
		params[i], err = json.Marshal(op)
		if err != nil {
			return nil, protocolError(err)
		}
		changed = true
	}
	if !changed {
		return message, nil
	}
	var err error
	request["params"], err = json.Marshal(params)
	if err != nil {
		return nil, protocolError(err)
	}
	result, err := json.Marshal(request)
	if err != nil {
		return nil, protocolError(err)
	}
	return result, nil
}

func protocolError(cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "Cannot decode OVSDB request", Cause: cause}
}

func failure(action, target string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: action,
		Fields: []diagnostic.Field{{Label: "endpoint", Value: target}}, Cause: cause}
}

func conflict(path string) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "OVS socket view is already occupied",
		Fields: []diagnostic.Field{{Label: "existing path", Value: path}},
		Hint:   fmt.Sprintf("Use a private directory for the adapter, not the host OVS directory (%s).", path)}
}
