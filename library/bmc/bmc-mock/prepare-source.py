#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Integrate vmctl boot, power and media operations into pinned bmc-mock."""

from hashlib import sha256
from pathlib import Path
import sys


def transform(root):
    updates = {}
    for name, fingerprint, replacements in EDITS:
        path = root / name
        original = path.read_bytes()
        if sha256(original).hexdigest() != fingerprint:
            raise ValueError(f"unexpected pinned source contents: {path}")
        lines = original.decode().splitlines(keepends=True)
        rewritten = []
        cursor = 0
        for first, stop, fragments in replacements:
            rewritten.extend(lines[cursor:first - 1])
            for fragment in fragments:
                if isinstance(fragment, str):
                    rewritten.append(fragment)
                else:
                    first_copy, stop_copy, indent = fragment
                    for line in lines[first_copy - 1:stop_copy - 1]:
                        rewritten.append(" " * indent + line.lstrip(" ") if indent is not None else line)
            cursor = stop - 1
        rewritten.extend(lines[cursor:])
        updates[path] = "".join(rewritten).encode()
    for path, contents in updates.items():
        path.write_bytes(contents)


# Locations use one-based, half-open line ranges in the checksum-verified input.
# A tuple copies lines at build time, with an optional indentation override.
EDITS = (
    (
        'crates/bmc-mock/src/lib.rs',
        '17490981ab833e8964077b1feb001fdbbcd2231626d19bd29e734a1052a18f6d',
        (
            # Extend the backend contract with identity checks and explicit media boot.
            (323, 323, (
                """
    fn virtual_media_id(
        &self,
        _device: &str,
        _image: &str,
    ) -> impl Future<Output = Result<Option<String>, ActionError>> + Send {
        async { Ok(None) }
    }

    fn boot_virtual_media_once(
        &self,
        _device: &str,
        _image: &str,
        _media_id: &str,
    ) -> impl Future<Output = Result<(), ActionError>> + Send {
        async {
""",
                (288, 289, 12),
                """                "explicit media boot is unsupported"
            )))
        }
    }
""",
            )),
        ),
    ),
    (
        'crates/bmc-mock/src/libvirt/mod.rs',
        '286736dd09e599f03e17015097f9a2cb0d281f3cfa7b6f36464486f587191f8d',
        (
            # Define the media-import watchdog and route new operations through the actor.
            (49, 49, (
                """
/// Margin after the vm adapter's import budget for its startup and its five-second cleanup
/// of a failed insert.
const IMPORT_WATCHDOG_GRACE: Duration = Duration::from_secs(10);
""",
            )),
            (140, 141, (
                """/// deadline, except that a vm adapter media insert gets the import budget the adapter reports
/// plus ten seconds, and up to five seconds of cleanup. Failed or unrecognized observations
/// return Unknown.
""",
            )),
            (154, 154, (
                """    MediaIdentity {
        device: String,
        image: String,
        reply: oneshot::Sender<Result<Option<String>, ActionError>>,
    },
    BootMedia {
        device: String,
        image: String,
        media_id: String,
        reply: oneshot::Sender<Result<(), ActionError>>,
    },
""",
            )),
            (155, 156, (
                """    SendPowerCommand {
""",
                (588, 589, None),
                """    },
""",
            )),
            # Pass the command-specific watchdog budget into virsh.
            (217, 218, (
                """    async fn virsh_output(&self, arguments: &[&str], timeout: Duration) -> eyre::Result<Output> {
""",
            )),
            (236, 237, (
                """        let completion = tokio::time::timeout(timeout, async {
""",
            )),
            (263, 264, (
                """                    Err(_) => eyre::eyre!("{command} timed out after {timeout:?}"),
""",
            )),
            (274, 275, (
                """        self.virsh_within(arguments, VIRSH_COMMAND_TIMEOUT).await
    }

    async fn virsh_within(&self, arguments: &[&str], timeout: Duration) -> eyre::Result<Output> {
        let output = self.virsh_output(arguments, timeout).await?;
""",
            )),
            # Consume a one-time boot override after a successful boot command.
            (291, 293, (
                """    async fn complete_boot_command(&mut self, command: &str) -> eyre::Result<()> {
        self.domain_command(command).await?;
""",
            )),
            (301, 301, (
                """    }

""",
                (291, 292, None),
                """        self.complete_boot_command("start").await
    }

    async fn reset_or_reboot(&mut self, command: &str) -> eyre::Result<()> {
        if self.config.uri == "vm:///system" {
            self.complete_boot_command(command).await
        } else {
            self.domain_command(command).await
        }
""",
            )),
            # Bind media identity and one-time boot to the same attachment.
            (378, 378, (
                """    // Reconcile just this device inside the actor before answering the synchronous
    // OEM request. Do not reapply ordinary disk/network policy during a media boot.
    async fn reconcile_requested_media(
        &mut self,
        device: &str,
        image: &str,
""",
                (403, 404, None),
                """        if self.config.uri != "vm:///system" || device != "ConfigCd" {
""",
                (416, 417, 12),
                """                "explicit media boot is unsupported"
            )));
        }
        let state = self
            .system_state
            .as_ref()
""",
                (307, 308, None),
                (370, 371, None),
                """                ActionError::Internal(eyre::eyre!(
""",
                (319, 320, 20),
                """                ))
            })?;
        let system = state.controlled_system().ok_or_else(|| {
            ActionError::Internal(eyre::eyre!(
""",
                (324, 325, None),
                """            ))
        })?;
        let desired = AppliedState::from(system)
            .virtual_media
            .remove(device)
""",
                (370, 371, None),
                """                ActionError::BadRequest(eyre::eyre!("configuration media device is unavailable"))
            })?;
        if desired["Image"].as_str() != Some(image)
            || desired["Inserted"] != true
            || desired["WriteProtected"] != true
        {
""",
                (416, 417, 12),
                """                "boot requires the exact inserted read-only image and media identity"
            )));
        }
        if self.applied_state.virtual_media.get(device) != Some(&desired) {
            self.apply_virtual_media(&desired).await?;
""",
                (517, 518, None),
                """                .virtual_media
                .insert(device.to_owned(), desired);
        }
        Ok(())
    }

    async fn inserted_media_id(
        &mut self,
        device: &str,
        image: &str,
    ) -> Result<Option<String>, ActionError> {
        if self.config.uri != "vm:///system" {
            return Ok(None);
        }
        self.reconcile_requested_media(device, image).await?;
        let target = self.target_for_device(device)?;
""",
                (379, 381, None),
                """            .await
""",
                (424, 425, None),
                """        let text = String::from_utf8(output.stdout).map_err(|error| {
            ActionError::Internal(eyre::Report::new(error).wrap_err("invalid block list"))
        })?;
        let mut identity = None;
        for line in text.lines() {
            let fields: Vec<_> = line.split_whitespace().collect();
            if fields.len() == 4 && fields[2] == target {
                let id = fields[3]
                    .strip_prefix("vm-media://")
                    .filter(|id| !id.is_empty())
""",
                (370, 371, 20),
                (371, 372, 24),
                """                            "backend did not supply a media identity"
                        ))
                    })?;
                if identity.replace(id.to_owned()).is_some() {
""",
                (813, 814, None),
                """                        "multiple media identities match the device"
                    )));
                }
            }
        }
        Ok(identity)
    }

    async fn boot_virtual_media_once(
        &mut self,
        device: &str,
        image: &str,
        media_id: &str,
""",
                (403, 404, None),
                """        if self.inserted_media_id(device, image).await?.as_deref() != Some(media_id) {
""",
                (416, 417, 12),
                """                "inserted media identity changed"
            )));
        }
""",
                (379, 380, None),
                """            .virsh(&["boot-selection", &self.config.domain])
            .await
""",
                (424, 425, None),
                """        let selection: serde_json::Value =
            serde_json::from_slice(&output.stdout).map_err(|error| {
                ActionError::Internal(eyre::Report::new(error).wrap_err("invalid boot selection"))
            })?;
        if selection["reserved"]["media_id"].as_str() == Some(media_id) {
            return Ok(());
        }
        if selection["attempt"]["media_id"].as_str() == Some(media_id) {
            return match selection["attempt"]["state"].as_str() {
                Some("started") => Ok(()),
                Some("uncertain") => Err(ActionError::BadRequest(eyre::eyre!(
                    "previous media boot outcome is uncertain; inspect the target before rearming"
                ))),
                _ => Err(ActionError::BadRequest(eyre::eyre!(
                    "unrecognized media boot attempt"
                ))),
            };
        }
        match selection["pending"]["boot_device"].as_str() {
            Some("network") => {
                self.virsh(&["boot-default", &self.config.domain])
                    .await
""",
                (617, 618, None),
                """            }
            Some("media") if selection["pending"]["media_id"].as_str() != Some(media_id) => {
""",
                (416, 417, None),
                """                    "another media boot selection is pending"
                )));
            }
            _ => {}
        }
        self.virsh(&["boot-once-media", &self.config.domain, media_id])
            .await
""",
                (424, 425, None),
                (379, 380, None),
                """            .virsh(&["domstate", &self.config.domain])
            .await
""",
                (424, 425, None),
                """        let command = match String::from_utf8_lossy(&output.stdout).trim() {
            "running" => "reset",
            "shut off" => "start",
            _ => {
""",
                (416, 417, None),
                """                    "target power state is not bootable"
                )));
            }
        };
        // Preserve ordinary Redfish policy; the daemon owns the exact media attempt.
        self.domain_command(command)
            .await
""",
                (488, 489, None),
                """    }

""",
            )),
            # Choose the media-import watchdog before invoking virsh.
            (436, 437, (
                """        // The VM adapter replaces media atomically and preserves identical content on retry.
        let timeout = if self.config.uri == "vm:///system" {
            self.import_budget().await? + IMPORT_WATCHDOG_GRACE
        } else {
""",
                (436, 437, 12),
                """            VIRSH_COMMAND_TIMEOUT
        };
""",
            )),
            (443, 449, (
                """        self.virsh_within(
            &[
""",
                (444, 447, 16),
                """                "--persistent",
            ],
            timeout,
        )
""",
            )),
            (451, 451, (
                """    }

    /// The import budget the vm daemon grants this BMC, as the vm adapter reports it.
    async fn import_budget(&self) -> eyre::Result<Duration> {
        #[derive(serde::Deserialize)]
        struct MediaLimits {
            import_timeout_ms: u64,
        }
        let output = self.virsh(&["media-limits", &self.config.domain]).await?;
        let limits: MediaLimits = serde_json::from_slice(&output.stdout)
            .context("vm adapter reported invalid media limits")?;
        Ok(Duration::from_millis(limits.import_timeout_ms))
""",
            )),
            # Reapply the configured boot order before VM adapter resets.
            (591, 594, (
                """        // Native libvirt loads saved XML only at cold start. The VM adapter also
        // consumes its boot selection on reset, so reapply it before every boot.
        if matches!(reset_type, On | ForceOn | PowerCycle)
            || (self.config.uri == "vm:///system"
                && matches!(reset_type, GracefulRestart | ForceRestart | FullPowerCycle))
        {
""",
            )),
            (607, 608, (
                """                .reset_or_reboot("reboot")
""",
            )),
            (611, 612, (
                """                .reset_or_reboot("reset")
""",
            )),
            # Expose the new backend operations to callers.
            (675, 675, (
                """            LibvirtMessage::MediaIdentity {
                device,
                image,
                reply,
            } => {
                let result = self.inserted_media_id(&device, &image).await;
                if let Err(result) = reply.send(result) {
                    match result {
                        Err(error) => {
                            tracing::warn!(%error, "media identity requester disconnected")
                        }
                        Ok(_) => tracing::debug!("media identity requester disconnected"),
                    }
                }
""",
                (682, 683, None),
                """            }
            LibvirtMessage::BootMedia {
                device,
                image,
                media_id,
                reply,
            } => {
                let result = self
                    .boot_virtual_media_once(&device, &image, &media_id)
                    .await;
""",
                (686, 687, None),
                """                if let Err(result) = reply.send(result) {
                    match result {
                        Err(error) => tracing::warn!(%error, "media boot requester disconnected"),
                        Ok(()) => {
                            tracing::debug!("media boot requester disconnected after completion")
                        }
                    }
                }
""",
                (682, 683, None),
                """            }
""",
            )),
            (732, 732, (
                """    async fn virtual_media_id(
        &self,
        device: &str,
        image: &str,
    ) -> Result<Option<String>, ActionError> {
""",
                (724, 725, None),
                """        self.mailbox
            .send(LibvirtMessage::MediaIdentity {
                device: device.into(),
                image: image.into(),
                reply,
            })
            .map_err(|error| ActionError::Internal(error.into()))?;
        result
            .await
            .map_err(|error| ActionError::Internal(error.into()))?
    }

    async fn boot_virtual_media_once(
        &self,
        device: &str,
        image: &str,
        media_id: &str,
""",
                (739, 740, None),
                (724, 725, None),
                """        self.mailbox
            .send(LibvirtMessage::BootMedia {
                device: device.into(),
                image: image.into(),
                media_id: media_id.into(),
                reply,
            })
            .map_err(|error| ActionError::Internal(error.into()))?;
        result
            .await
            .map_err(|error| ActionError::Internal(error.into()))?
    }

""",
            )),
        ),
    ),
    (
        'crates/bmc-mock/src/main.rs',
        '70ea49f5b65a120a9febb7f3ca605e6e1732175e99d4daaed35d4515cdbab35f',
        (
            # Expose the DPU configuration CD to the VM adapter.
            (296, 297, (
                """            MachineRole::Dpu => Some(vec![VirtualMediaDeviceConfig {
""",
                (291, 294, 16),
                """            }]),
""",
            )),
        ),
    ),
    (
        'crates/bmc-mock/src/redfish/computer_system.rs',
        '58e12e09af5b5684e0f44bad7970f2429cb8e1e235c0ae44cfd148aa632f3f73',
        (
            # Map the HPE graceful reset request to the warm reset operation.
            (923, 923, (
                """    // HPE iLO uses GracefulRestart for a warm reset even without a running OS.
    let reset_type = match (state.bmc_vendor, reset_type) {
        (redfish::oem::BmcVendor::Hpe, crate::ResourceResetType::GracefulRestart) => {
            crate::ResourceResetType::ForceRestart
        }
        (_, reset_type) => reset_type,
    };

""",
            )),
        ),
    ),
    (
        'crates/bmc-mock/src/redfish/virtual_media.rs',
        'f536db3d6d982ad4fab1b67ac8be308788c6b93977a28c4acb84ac51ddfc1756',
        (
            # Expose media identity and the explicit boot action through Redfish.
            (132, 132, (
                """        .route(
            &format!(
                "{}/Actions/Oem/VM.BootOnce",
                resource(SYSTEM_ID, DEVICE_ID).odata_id
            ),
            post(boot_once::<C>),
        )
""",
            )),
            (167, 168, (
                """    let mut body = device.to_json(&system_id);
    if device_id == "ConfigCd"
        && body["Inserted"] == true
        && body["WriteProtected"] == true
        && let Some(image) = body["Image"].as_str()
        && let Some(callbacks) = &state.callbacks
    {
        match callbacks.virtual_media_id(&device_id, image).await {
            Ok(Some(id)) => body["Oem"] = json!({"VM": {"MediaId": id}}),
            Ok(None) => {}
            Err(error) => return media_error(error),
        }
    }
    body.into_ok_response()
}

fn media_error(error: crate::ActionError) -> Response {
    let status = match &error {
        crate::ActionError::BadRequest(_) => axum::http::StatusCode::BAD_REQUEST,
        crate::ActionError::Internal(_) => axum::http::StatusCode::INTERNAL_SERVER_ERROR,
    };
    tracing::warn!(%error, "explicit media operation failed");
    json!(error.to_string()).into_response(status)
}

async fn boot_once<C: Callbacks>(
""",
                (171, 174, None),
                """) -> Response {
""",
                (175, 176, None),
                """        .system_state
""",
                (161, 163, None),
                """        .and_then(|media| media.find_device(&device_id))
    else {
""",
                (165, 166, None),
                """    };
    let (Some(image), Some(id)) = (
        request.get("Image").and_then(serde_json::Value::as_str),
        request.get("MediaId").and_then(serde_json::Value::as_str),
    ) else {
        return http::bad_request("Image and MediaId must be strings");
    };
    {
        let current = device.media.lock().expect("mutex poisoned");
        if device_id != "ConfigCd"
            || !current.inserted
            || !current.write_protected
            || current.image.as_deref() != Some(image)
            || id.is_empty()
        {
            return http::bad_request(
                "boot requires the exact inserted read-only image and media identity",
            );
        }
    }
    let Some(callbacks) = &state.callbacks else {
        return http::bad_request("media boot backend is unavailable");
    };
    match callbacks
        .boot_virtual_media_once(&device_id, image, id)
        .await
    {
        Ok(()) => json!({"MediaId": id, "Image": image}).into_ok_response(),
        Err(error) => media_error(error),
    }
""",
            )),
        ),
    ),
)


if __name__ == "__main__":
    try:
        transform(Path(sys.argv[1]))
    except (IndexError, OSError, ValueError) as error:
        sys.exit(str(error))
