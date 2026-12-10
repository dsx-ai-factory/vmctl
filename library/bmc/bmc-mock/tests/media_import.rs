// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

#[tokio::test]
async fn import_watchdog_follows_the_reported_budget() {
    let (dir, backend, _router, _state) = fixture().await;
    fs::write(
        &backend.config.virsh_path,
        r#"#!/bin/sh
case "$3" in
 media-limits) printf '{"protocol_version":1,"max_upload_bytes":1,"import_timeout_ms":1000}\n';;
 *) exec sleep 12;;
esac
"#,
    )
    .unwrap();
    let started = Instant::now();
    let command = ["domstate", backend.config.domain.as_str()];
    let (import, ordinary) = tokio::join!(
        backend.insert_virtual_media("ConfigCd", "http://example.invalid/image.iso", true),
        backend.virsh(&command),
    );
    let error = import.unwrap_err();
    assert!(error.to_string().contains("timed out after 11s"), "{error}");
    assert!(
        ordinary.is_ok(),
        "non-import command inherited the media watchdog: {ordinary:?}"
    );
    assert!(started.elapsed() < Duration::from_secs(17));
    assert_eq!(VIRSH_COMMAND_TIMEOUT, Duration::from_secs(30));
    assert_eq!(VIRSH_CLEANUP_TIMEOUT, Duration::from_secs(5));
    drop(dir);
}

#[tokio::test]
async fn import_reports_adapter_failures() {
    let (dir, backend, _router, _state) = fixture().await;
    for (script, expected) in [
        // An adapter that cannot report a budget gets no insert.
        ("media-limits) echo no-limits >&2; exit 4;;", "no-limits"),
        ("media-limits) echo '{}';;", "invalid media limits"),
        (
            "media-limits) echo '{\"import_timeout_ms\":1000}';; attach-device) echo import-failed >&2; exit 3;;",
            "import-failed",
        ),
    ] {
        fs::write(
            &backend.config.virsh_path,
            format!(
                "#!/bin/sh\nprintf '%s\\n' \"$3\" >> \"$(dirname \"$0\")/log\"\ncase \"$3\" in\n {script}\nesac\n"
            ),
        )
        .unwrap();
        fs::write(dir.path().join("log"), "").unwrap();
        let error = backend
            .insert_virtual_media("ConfigCd", "http://example.invalid/image.iso", true)
            .await
            .unwrap_err();
        assert!(format!("{error:#}").contains(expected), "{error:#}");
        let attached = fs::read_to_string(dir.path().join("log"))
            .unwrap()
            .contains("attach-device");
        assert_eq!(attached, expected == "import-failed", "{script}");
    }
}
