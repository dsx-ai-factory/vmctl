// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package main

import (
	"path/filepath"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func TestARM64BuildArguments(t *testing.T) {
	for _, image := range []string{"roots/ubuntu-24.04-arm64", "roots/ubuntu-26.04-arm64", "bmc/arm64"} {
		t.Run(image, func(t *testing.T) {
			path := filepath.Join("../../library", image, "build/Image.pkr.hcl")
			if _, err := inspectRecipe(path); err != nil {
				t.Fatal(err)
			}
			file, diags := hclparse.NewParser().ParseHCLFile(path)
			if diags.HasErrors() {
				t.Fatal(diags)
			}
			vars := map[string]cty.Value{}
			var source *hclsyntax.Body
			for _, block := range file.Body.(*hclsyntax.Body).Blocks {
				switch block.Type {
				case "variable":
					switch block.Labels[0] {
					case "qemu_cpu_model", "qemu_accelerator", "bmc_cpu_model", "bmc_accelerator":
						value, d := block.Body.Attributes["default"].Expr.Value(nil)
						if d.HasErrors() {
							t.Fatal(d)
						}
						vars[block.Labels[0]] = value
					}
				case "source":
					source = block.Body
				}
			}
			check := func(cpu, accel string) {
				t.Helper()
				ctx := &hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(vars)}}
				for field, want := range map[string]string{"cpu_model": cpu, "accelerator": accel} {
					value, d := source.Attributes[field].Expr.Value(ctx)
					if d.HasErrors() {
						t.Fatal(d)
					}
					if got := value.AsString(); got != want {
						t.Fatalf("%s = %q, want %q", field, got, want)
					}
				}
			}
			check("host", "")
			if image == "bmc/arm64" {
				vars["bmc_cpu_model"] = cty.StringVal("host,sve=off")
				vars["bmc_accelerator"] = cty.StringVal("kvm")
				check("host,sve=off", "kvm")
			}
			vars["qemu_cpu_model"] = cty.StringVal("cortex-a72")
			vars["qemu_accelerator"] = cty.StringVal("tcg")
			check("cortex-a72", "tcg")
		})
	}
}
