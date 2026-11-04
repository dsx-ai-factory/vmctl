// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

#[tokio::test]
async fn import_watchdog_does_not_shorten_non_import_commands() {
    let (dir, mut backend, _router, _state) = fixture().await;
    fs::write(&backend.config.virsh_path, "#!/bin/sh\nexec sleep 7\n").unwrap();
    backend.media_policy = serde_json::from_str(
        r#"{"schema":"vmctl-virtual-media/v1","max_upload_bytes":8589934592,"import_timeout_seconds":1}"#,
    ).unwrap();
    let started = Instant::now();
    let command = ["domstate", backend.config.domain.as_str()];
    let (import, ordinary) = tokio::join!(
        backend.insert_virtual_media("ConfigCd", "http://example.invalid/image.iso", true),
        backend.virsh(&command),
    );
    let error = import.unwrap_err();
    assert!(error.to_string().contains("timed out after 6s"), "{error}");
    assert!(
        ordinary.is_ok(),
        "non-import command inherited the media watchdog: {ordinary:?}"
    );
    assert!(started.elapsed() < Duration::from_secs(12));
    assert_eq!(VIRSH_COMMAND_TIMEOUT, Duration::from_secs(30));
    assert_eq!(VIRSH_CLEANUP_TIMEOUT, Duration::from_secs(5));
    drop(dir);
}

#[tokio::test]
async fn import_preserves_child_failure_diagnostics() {
    let (_dir, backend, _router, _state) = fixture().await;
    fs::write(
        &backend.config.virsh_path,
        "#!/bin/sh\necho import-failed >&2\nexit 3\n",
    )
    .unwrap();
    let error = backend
        .insert_virtual_media("ConfigCd", "http://example.invalid/image.iso", true)
        .await
        .unwrap_err();
    assert!(error.to_string().contains("import-failed"), "{error}");
    assert!(error.to_string().contains("exited with"), "{error}");
}
