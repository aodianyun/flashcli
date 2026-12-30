//! Unit tests for the pure desktop helpers (no egui, no Windows APIs).

use super::*;

#[test]
fn prefer_ipv4_addrs_keeps_ipv6_fallback() {
    let v4a: SocketAddr = "203.0.113.1:443".parse().unwrap();
    let v4b: SocketAddr = "203.0.113.2:443".parse().unwrap();
    let v6a: SocketAddr = "[2001:db8::1]:443".parse().unwrap();
    let v6b: SocketAddr = "[2001:db8::2]:443".parse().unwrap();
    assert_eq!(
        prefer_ipv4_addrs(vec![v6a, v4a, v6b, v4b]),
        vec![v4a, v4b, v6a, v6b]
    );
    assert_eq!(prefer_ipv4_addrs(vec![v6a]), vec![v6a]);
    assert_eq!(prefer_ipv4_addrs(vec![v4a]), vec![v4a]);
    assert_eq!(resolve_prefer_ipv4("127.0.0.1:80").unwrap()[0].ip().to_string(), "127.0.0.1");
}

#[test]
fn cover_state_retries_failed_but_reuses_ready_and_loading() {
    let url = "https://cdn.test/a.jpg";
    let apps = vec![serde_json::json!({"cover_url": url})];
    let mut covers = HashMap::new();
    covers.insert(url.to_string(), AppCover::Failed);
    assert_eq!(
        cover_urls_to_fetch(&apps, &covers, false),
        vec![url.to_string()]
    );
    covers.insert(url.to_string(), AppCover::Loading);
    assert!(cover_urls_to_fetch(&apps, &covers, false).is_empty());
    let ctx = egui::Context::default();
    let tex = ctx.load_texture(
        "test-cover",
        egui::ColorImage::default(),
        egui::TextureOptions::LINEAR,
    );
    covers.insert(url.to_string(), AppCover::Ready(tex));
    assert!(cover_urls_to_fetch(&apps, &covers, false).is_empty());
    // Manual refresh ignores every cached state and re-fetches all URLs.
    assert_eq!(
        cover_urls_to_fetch(&apps, &covers, true),
        vec![url.to_string()]
    );
    assert_eq!(
        cover_urls_to_fetch(&apps, &HashMap::new(), false),
        vec![url.to_string()]
    );
    let no_cover = vec![serde_json::json!({"name": "x"})];
    assert!(cover_urls_to_fetch(&no_cover, &HashMap::new(), false).is_empty());
    // Duplicate URLs are requested once per refresh.
    let dup = vec![
        serde_json::json!({"cover_url": url}),
        serde_json::json!({"cover_url": url}),
    ];
    assert_eq!(
        cover_urls_to_fetch(&dup, &HashMap::new(), true),
        vec![url.to_string()]
    );
}

#[test]
fn agent_falls_back_to_next_resolved_address() {
    use std::io::{Read, Write};
    use std::net::TcpListener;

    let listener = TcpListener::bind("127.0.0.1:0").expect("bind IPv4 loopback");
    let addr = listener.local_addr().unwrap();
    let server = std::thread::spawn(move || {
        for _ in 0..2 {
            let (mut stream, _) = listener.accept().expect("accept");
            let mut buf = [0u8; 512];
            let _ = stream.read(&mut buf);
            let _ = stream.write_all(
                b"HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok",
            );
        }
    });
    let agent = agent_builder().timeout(Duration::from_secs(5)).build();
    let body = agent
        .get(&format!("http://127.0.0.1:{}/", addr.port()))
        .call()
        .expect("loopback request")
        .into_string()
        .unwrap();
    assert_eq!(body, "ok");

    let closed = TcpListener::bind("127.0.0.1:0").expect("bind a closed loopback port");
    let dead_v4 = closed.local_addr().unwrap();
    drop(closed);
    assert_ne!(dead_v4.port(), addr.port());
    let fallback = ureq::AgentBuilder::new()
        .resolver(move |_: &str| Ok(vec![dead_v4, addr]))
        .timeout(Duration::from_secs(5))
        .build();
    let body = fallback
        .get(&format!("http://example.test:{}/", addr.port()))
        .call()
        .expect("fallback to the next resolved address")
        .into_string()
        .unwrap();
    assert_eq!(body, "ok");
    server.join().unwrap();
}

#[test]
fn export_log_path_honors_the_test_directory() {
    let dir = std::env::temp_dir().join(format!("flashcli-export-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    std::env::set_var("FLASHCLI_DESKTOP_TEST_EXPORT_DIR", &dir);
    let path = export_log_path("flashserver.log").unwrap();
    std::env::remove_var("FLASHCLI_DESKTOP_TEST_EXPORT_DIR");
    assert_eq!(path, dir.join("flashserver.log"));
}

#[test]
fn model_rows_keep_model_id_and_bundle_ref() {
    let v = serde_json::json!({
        "models": [{
            "model": "ibm-granite/granite-4.0-h-350m:1.0.0",
            "bundle_ref": "xym/granite-4.0-h-350m:1.0.0",
            "weights_repo": "ibm-granite/granite-4.0-h-350m",
            "weights_source": "modelscope",
            "weights_revision": "8bd056d",
            "bundle_cached": true,
            "weights_cached": true,
            "serve": true,
            "bundle_bytes": 1.0,
            "runtime_bytes": 2.0,
            "weights_bytes": 3.0,
            "weights_key": "store/modelscope/ibm-granite__granite-4.0-h-350m@x",
            "preload": "preloaded",
            "resident": "stopped"
        }]
    });
    let rows = parse_models(&v, None);
    assert_eq!(rows.len(), 1);
    let row = &rows[0];
    assert_eq!(row.name, "ibm-granite/granite-4.0-h-350m:1.0.0");
    assert_eq!(row.bundle_ref, "xym/granite-4.0-h-350m:1.0.0");
    assert_eq!(row.model_name, "ibm-granite/granite-4.0-h-350m");
    assert_eq!(row.weights_source, "modelscope");
    assert_eq!(row.weights_revision, "8bd056d");
}

#[test]
fn model_rows_expose_runtime_cache_size_and_over_capacity() {
    let v = serde_json::json!({
        "models": [{
            "model": "xym/demo:1.0.0",
            "bundle_cached": true,
            "weights_cached": true,
            "bundle_bytes": 10.0,
            "runtime_bytes": 20.0,
            "weights_bytes": 30.0,
            "runtime_cache_bytes": 50.0,
            "runtime_cache_capacity_bytes": 40.0,
            "runtime_cache_over_capacity": true,
            "cache_key": "demo/1.0.0"
        }]
    });
    let rows = parse_models(&v, None);
    assert_eq!(rows.len(), 1);
    let row = &rows[0];
    assert_eq!(row.runtime_cache_bytes, 50.0);
    assert_eq!(row.runtime_cache_capacity_bytes, 40.0);
    assert!(row.runtime_cache_over_capacity);
    assert_eq!(row.total_bytes(), 110.0);
    assert_eq!(unique_model_bytes(&rows), 110.0);
    assert!(row.runtime_cache_text().contains("超出声明容量"));
    assert_eq!(storage_label("runtime_cache"), "运行时缓存");
}

#[test]
fn manual_load_accepts_model_name_and_bundle_ref() {
    let v = serde_json::json!({
        "models": [{
            "model": "ibm-granite/granite-4.0-h-350m:1.0.0",
            "weights_repo": "ibm-granite/granite-4.0-h-350m",
            "bundle_cached": true,
            "weights_cached": true,
            "serve": true,
        }]
    });
    let rows = parse_models(&v, None);
    assert_eq!(
        manual_load_ref("ibm-granite/granite-4.0-h-350m", &rows),
        "ibm-granite/granite-4.0-h-350m:1.0.0"
    );
    assert_eq!(
        manual_load_ref("  IBM-Granite/granite-4.0-h-350m ", &rows),
        "ibm-granite/granite-4.0-h-350m:1.0.0"
    );
    assert_eq!(
        manual_load_ref("xym/LightOnOCR-2-1B", &rows),
        "xym/LightOnOCR-2-1B"
    );
    assert_eq!(manual_load_ref("   ", &rows), "");
}

#[test]
fn resync_hub_reference_needs_a_published_model() {
    let v = serde_json::json!({
        "models": [
            {
                "model": "ibm-granite/granite-4.0-h-350m:1.0.0",
                "weights_repo": "ibm-granite/granite-4.0-h-350m",
                "bundle_cached": true,
                "weights_cached": true,
                "serve": true,
            },
            {
                "model": "demo",
                "weights_repo": "",
                "bundle_cached": true,
                "weights_cached": true,
            },
            {
                "model": "C:/bundles/demo",
                "weights_repo": "demo/model",
                "bundle_cached": true,
                "weights_cached": true,
            },
            {
                "model": "noweights",
                "weights_repo": "",
                "bundle_cached": true,
                "weights_cached": true,
            }
        ]
    });
    let rows = parse_models(&v, None);
    assert_eq!(
        hub_model_reference(&rows[0]),
        Some((
            "ibm-granite/granite-4.0-h-350m:1.0.0".to_string(),
            String::new()
        ))
    );
    assert_eq!(hub_model_reference(&rows[1]), None);
    assert_eq!(hub_model_reference(&rows[2]), None);
    assert_eq!(hub_model_reference(&rows[3]), None);
}

#[test]
fn usage_example_only_shows_the_inference_request() {
    let v = serde_json::json!({
        "models": [
            {
                "model": "xym/chat:1.0.0",
                "weights_repo": "org/chat",
                "bundle_cached": true,
                "weights_cached": true,
                "serve": true,
                "capabilities": ["openai.chat"],
                "owned_by": "flashcli",
                "variant": "sm89",
                "cache_key": "chat/1.0.0",
                "directory": "bundles/chat/1.0.0",
                "last_used": "2026-12-02T00:00:00Z",
            },
            {
                "model": "xym/embed:1.0.0",
                "weights_repo": "org/embed",
                "bundle_cached": true,
                "weights_cached": true,
                "serve": true,
                "capabilities": ["openai.embeddings"],
            },
            {
                "model": "xym/run:1.0.0",
                "weights_repo": "org/run",
                "bundle_cached": true,
                "weights_cached": true,
                "serve": false,
                "capabilities": [],
            }
        ]
    });
    let rows = parse_models(&v, None);
    let chat = usage_example(&rows[0], "http://127.0.0.1:8790/v1");
    assert!(chat.contains("/v1/chat/completions"));
    assert!(chat.contains("\"model\":\"xym/chat:1.0.0\""));
    assert!(!chat.contains("org/chat"));
    assert!(!chat.contains("/v1/models"));
    let embed = usage_example(&rows[1], "http://127.0.0.1:8790/v1");
    assert!(embed.contains("/v1/embeddings"));
    assert!(!embed.contains("/v1/models"));
    let run = usage_example(&rows[2], "http://127.0.0.1:8790/v1");
    assert!(!run.contains("curl"));
    assert!(run.contains("does not declare openai.chat"));

    assert_eq!(rows[0].owned_by, "flashcli");
    assert_eq!(rows[0].variant, "sm89");
    assert_eq!(rows[0].cache_key, "chat/1.0.0");
    assert_eq!(rows[0].directory, "bundles/chat/1.0.0");
    assert_eq!(rows[0].last_used, "2026-12-02T00:00:00Z");
}

#[test]
fn settings_idle_stop_defaults_and_zero() {
    assert_eq!(parse_idle_stop(&serde_json::json!({})), "600");
    assert_eq!(
        parse_idle_stop(&serde_json::json!({"scheduler": {"idle_stop_seconds": 0}})),
        "0"
    );
    assert_eq!(
        parse_idle_stop(&serde_json::json!({"scheduler": {"idle_stop_seconds": 120}})),
        "120"
    );
}

#[test]
fn settings_max_loaded_defaults_and_zero() {
    assert_eq!(parse_max_loaded(&serde_json::json!({})), "0");
    assert_eq!(
        parse_max_loaded(&serde_json::json!({"scheduler": {"max_loaded": 0}})),
        "0"
    );
    assert_eq!(
        parse_max_loaded(&serde_json::json!({"scheduler": {"max_loaded": 2}})),
        "2"
    );
}

#[test]
fn resync_prefers_the_recorded_requested_form() {
    let versionless = serde_json::json!({"models": [{
        "model": "ns/model:1.0.0",
        "requested": "ns/model",
        "bundle_cached": true,
        "weights_cached": true
    }]});
    let rows = parse_models(&versionless, None);
    assert_eq!(
        hub_model_reference(&rows[0]),
        Some(("ns/model".to_string(), String::new()))
    );

    let pinned = serde_json::json!({"models": [{
        "model": "ns/model:1.0.0",
        "requested": "ns/model:1.0.0",
        "bundle_cached": true,
        "weights_cached": true
    }]});
    let rows = parse_models(&pinned, None);
    assert_eq!(
        hub_model_reference(&rows[0]),
        Some(("ns/model:1.0.0".to_string(), String::new()))
    );
    assert_eq!(model_id_version("ns/model:1.0.0"), "1.0.0");
    assert_eq!(model_id_version("ns/model"), "");
}

#[test]
fn clean_result_reports_real_skip_reasons() {
    let v = serde_json::json!({
        "freed_bytes": 1024.0,
        "results": [
            { "model": "xym/a:1", "removed": true },
            { "model": "xym/b:1", "skipped": "loaded" },
            { "model": "xym/c:1", "skipped": "busy" },
            { "model": "xym/d:1", "skipped": "model is not cached" }
        ]
    });
    let note = format_clean_result(&v);
    assert!(note.contains("已清理 1 个模型"), "{note}");
    assert!(note.contains("xym/b:1: 已启动"), "{note}");
    assert!(note.contains("xym/c:1: 推理中"), "{note}");
    assert!(note.contains("xym/d:1: model is not cached"), "{note}");
    assert!(!note.contains("已加载/占用中"), "{note}");
}

#[test]
fn catalog_rows_use_model_name() {
    let v = serde_json::json!({
        "total": 1,
        "organization_id": 0,
        "repos": [{
            "id": 7,
            "name": "granite-4.0-h-350m",
            "model_name": "ibm-granite/granite-4.0-h-350m",
            "namespace": "xym",
            "organization": { "name": "xym", "display_name": "Xym" },
            "version": "1.0.0",
            "version_count": 2,
            "downloads": 3,
            "updated_at": "2026-12-02T16:29:29.349+08:00",
            "model_name_count": 2,
            "platform": { "name": "modelscope", "display_name": "ModelScope" },
            "gpu_models": [{ "name": "sm86-cu130-linux-x86_64-py312" }],
            "tags": [{ "name": "文本" }]
        }]
    });
    let (repos, total, org) = parse_catalog(&v);
    assert_eq!(total, 1);
    assert_eq!(org, 0);
    assert_eq!(repos.len(), 1);
    let r = &repos[0];
    assert_eq!(r.model_name, "ibm-granite/granite-4.0-h-350m");
    assert_eq!(r.namespace, "xym");
    assert_eq!(r.name, "granite-4.0-h-350m");
    assert_eq!(r.version, "1.0.0");
    assert_eq!(r.versions, 2);
    assert_eq!(r.platform, "ModelScope");
    assert_eq!(r.updated, "2026-12-02");
    assert_eq!(r.hardware, vec!["sm86-cu130-linux-x86_64-py312"]);
}

#[test]
fn hub_detail_target_uses_the_model_id_but_pins_the_repo() {
    let row = HubRepo {
        namespace: "xym".into(),
        name: "granite-4.0-h-350m".into(),
        model_name: "ibm-granite/granite-4.0-h-350m".into(),
        platform: String::new(),
        tags: Vec::new(),
        version: String::new(),
        versions: 0,
        downloads: 0,
        updated: String::new(),
        hardware: Vec::new(),
    };
    assert_eq!(
        hub_detail_target(&row),
        (
            "xym/granite-4.0-h-350m".to_string(),
            "ibm-granite/granite-4.0-h-350m".to_string()
        )
    );
    let single = HubRepo {
        model_name: "pp-ocrv6".into(),
        namespace: "AMD".into(),
        name: "pp-ocrv6".into(),
        ..row
    };
    assert_eq!(
        hub_detail_target(&single),
        ("AMD/pp-ocrv6".to_string(), "AMD/pp-ocrv6".to_string())
    );
}

#[test]
fn short_date_keeps_short_or_unparseable_values() {
    assert_eq!(short_date("2026-12-02T16:29:29.349+08:00"), "2026-12-02");
    assert_eq!(short_date(""), "");
    assert_eq!(short_date("3 天前"), "3 天前");
}

#[test]
fn probe_log_contains_request_response_and_timing() {
    let body = serde_json::json!({
        "model": "demo/model:1.0.0",
        "messages": [{ "role": "user", "content": "ping" }],
        "max_tokens": 8,
    });
    let ok = serde_json::json!({ "choices": [{ "message": { "content": "pong" } }] });
    let (is_ok, log) = format_probe_log(
        "http://127.0.0.1:18790",
        "demo/model:1.0.0",
        &body,
        &Ok(ok),
        Duration::from_millis(1234),
    );
    assert!(is_ok);
    assert!(log.contains("POST http://127.0.0.1:18790/v1/chat/completions"));
    assert!(log.contains("\"model\": \"demo/model:1.0.0\""));
    assert!(log.contains("响应: HTTP 200"));
    assert!(log.contains("\"content\": \"pong\""));
    assert!(log.contains("耗时: 1.23s"));

    let (is_ok, log) = format_probe_log(
        "http://127.0.0.1:18790",
        "demo/model:1.0.0",
        &body,
        &Err("HTTP 503 no_placement resource_exhausted".to_string()),
        Duration::from_millis(250),
    );
    assert!(!is_ok);
    assert!(log.contains("响应: 失败"));
    assert!(log.contains("no_placement"));
    assert!(log.contains("显存不足"));
}

#[test]
fn open_external_records_links_in_test_mode() {
    let path = std::env::temp_dir().join(format!("flashcli-links-{}.txt", std::process::id()));
    let _ = std::fs::remove_file(&path);
    std::env::set_var("FLASHCLI_DESKTOP_TEST_LINKS", &path);
    open_external("http://127.0.0.1:1/docs").unwrap();
    let text = std::fs::read_to_string(&path).unwrap();
    std::env::remove_var("FLASHCLI_DESKTOP_TEST_LINKS");
    let _ = std::fs::remove_file(&path);
    assert_eq!(text.trim(), "http://127.0.0.1:1/docs");
}

#[cfg(windows)]
#[test]
fn single_instance_scopes_get_distinct_names() {
    let a = single_instance::instance_name_for_test(r"C:\Users\a\AppData\Local\flashcli-desktop");
    let b = single_instance::instance_name_for_test(r"C:\Users\a\AppData\Local\flashcli-desktop-test");
    assert!(a.starts_with("Local\\flashcli-desktop-single-instance-"));
    assert_ne!(a, b);
}

#[cfg(windows)]
#[test]
fn single_instance_guard_detects_a_second_owner() {
    let name = format!("Local\\flashcli-desktop-test-{}", std::process::id());
    assert!(!single_instance::acquire_for_test(&name));
    assert!(single_instance::acquire_for_test(&name));
}

#[cfg(target_os = "linux")]
#[test]
fn single_instance_guard_detects_a_second_owner() {
    let scope = std::env::temp_dir().join(format!(
        "flashcli-desktop-single-test-{}",
        std::process::id()
    ));
    let _ = std::fs::create_dir_all(&scope);
    let scope = scope.to_string_lossy().into_owned();
    assert!(!single_instance::acquire_for_test(&scope));
    assert!(single_instance::acquire_for_test(&scope));
    let _ = std::fs::remove_dir_all(&scope);
}

#[test]
fn hub_preload_request_uses_the_model_id() {
    let v = serde_json::json!({
        "total": 2,
        "organization_id": 7,
        "repos": [
            {
                "id": 7,
                "name": "granite-4.0-h-350m",
                "model_name": "ibm-granite/granite-4.0-h-350m",
                "namespace": "xym",
                "organization": { "name": "xym", "display_name": "Xym" },
                "version": "1.0.0",
                "version_count": 2,
                "downloads": 3,
                "tags": []
            },
            {
                "id": 8,
                "name": "light",
                "model_name": "lightonai/LightOnOCR-2-1B",
                "namespace": "xym",
                "organization": { "name": "xym", "display_name": "Xym" },
                "version": "",
                "version_count": 1,
                "downloads": 0,
                "tags": []
            }
        ]
    });
    let (repos, _, _) = parse_catalog(&v);
    assert_eq!(repos[0].version, "1.0.0");
    assert_eq!(
        hub_preload_request(&repos[0]),
        Some(("ibm-granite/granite-4.0-h-350m:1.0.0".to_string(), None))
    );
    assert_eq!(
        hub_preload_request(&repos[1]),
        Some(("lightonai/LightOnOCR-2-1B".to_string(), None))
    );
}

#[test]
fn firewall_ports_accept_ports_and_ranges() {
    assert!(valid_firewall_ports(""));
    assert!(valid_firewall_ports("   "));
    assert!(valid_firewall_ports("8790"));
    assert!(valid_firewall_ports("18000-18999"));
    assert!(valid_firewall_ports("8790, 18000-18999, 20000"));
    assert!(valid_firewall_ports(" 18000 - 18999 "));
    assert!(valid_firewall_ports("1-65535"));
}

#[test]
fn firewall_ports_reject_invalid_input() {
    for value in [
        "0",
        "8790,",
        ",8790",
        "8790,,8800",
        "abc",
        "18000-",
        "-18999",
        "18999-18000",
        "0-100",
        "70000",
        "1.5",
    ] {
        assert!(!valid_firewall_ports(value), "accepted {value:?}");
    }
}

#[test]
fn app_platform_support_checks_os_and_arch() {
    let supported = serde_json::json!({
        "supported": {"os": [app_os_key()], "arch": [app_arch_key()]}
    });
    assert!(app_platform_supported(&supported));

    let other_os = if app_os_key() == "linux" { "windows" } else { "linux" };
    let wrong_os = serde_json::json!({
        "supported": {"os": [other_os], "arch": [app_arch_key()]}
    });
    assert!(!app_platform_supported(&wrong_os));
    assert!(!app_platform_supported(&serde_json::json!({})));
}

#[test]
fn install_command_prefers_the_arch_specific_entry() {
    let mut commands = serde_json::Map::new();
    commands.insert(
        app_os_key().to_string(),
        Value::String("echo generic".into()),
    );
    commands.insert(
        format!("{}/{}", app_os_key(), app_arch_key()),
        Value::String("echo arch".into()),
    );
    let manifest = serde_json::json!({"install": {"commands": commands}});
    assert_eq!(install_command(&manifest).as_deref(), Some("echo arch"));
    assert_eq!(install_command(&serde_json::json!({})), None);
}

#[test]
fn app_cover_url_ignores_blank_values() {
    let app = serde_json::json!({"cover_url": " https://cdn.test/a.png "});
    assert_eq!(app_cover_url(&app).as_deref(), Some("https://cdn.test/a.png"));
    assert_eq!(app_cover_url(&serde_json::json!({"cover_url": "  "})), None);
    assert_eq!(app_cover_url(&serde_json::json!({})), None);
}

#[test]
fn app_install_commands_lists_every_platform() {
    let manifest = serde_json::json!({"install": {"commands": {
        "windows": "irm x | iex",
        "linux": "curl -fsSL x | bash",
        "darwin/x86_64": "https://example.com/dmg"
    }}});
    let commands = app_install_commands(&manifest);
    let keys: Vec<&str> = commands.iter().map(|(k, _)| k.as_str()).collect();
    assert_eq!(keys, vec!["darwin/x86_64", "linux", "windows"]);
    assert_eq!(commands[0].1, "https://example.com/dmg");
    assert!(app_install_commands(&serde_json::json!({})).is_empty());
}

#[test]
fn app_platform_command_key_prefers_the_arch_key() {
    let manifest = serde_json::json!({"install": {"commands": {
        (app_os_key()): "generic",
        (format!("{}/{}", app_os_key(), app_arch_key())): "exact"
    }}});
    assert_eq!(
        app_platform_command_key(&manifest).as_deref(),
        Some(format!("{}/{}", app_os_key(), app_arch_key()).as_str())
    );
    let generic = serde_json::json!({"install": {"commands": {(app_os_key()): "generic"}}});
    assert_eq!(app_platform_command_key(&generic).as_deref(), Some(app_os_key()));
    assert_eq!(app_platform_command_key(&serde_json::json!({})), None);
}

#[test]
fn csv_list_joins_strings_only() {
    let value = serde_json::json!(["linux", "darwin", 3]);
    assert_eq!(csv_list(&value), "linux, darwin");
    assert_eq!(csv_list(&serde_json::json!(null)), "");
}

#[test]
fn app_domains_are_unique_ordered_and_skip_blanks() {
    let list = vec![
        serde_json::json!({"domain": "专用Agent"}),
        serde_json::json!({"domain": "Zebra"}),
        serde_json::json!({"domain": "通用Agent"}),
        serde_json::json!({"domain": "音视频制作"}),
        serde_json::json!({"domain": "Alpha"}),
        serde_json::json!({"domain": " 通用Agent "}),
        serde_json::json!({"domain": ""}),
        serde_json::json!({}),
    ];
    assert_eq!(
        app_domains(&list),
        vec!["通用Agent", "专用Agent", "音视频制作", "Alpha", "Zebra"]
    );
    assert!(app_domains(&[]).is_empty());
}

#[test]
fn detail_local_merge_replaces_the_state() {
    let mut detail = serde_json::json!({"local": {"state": "ready", "models": []}});
    merge_detail_local(&mut detail, Some(serde_json::json!({"state": "stopped"})));
    assert_eq!(detail["local"]["state"], "stopped");
    // Uninstalled: the local block is emptied.
    merge_detail_local(&mut detail, None);
    assert_eq!(detail["local"], serde_json::json!({}));
}

#[test]
fn list_state_merge_updates_the_installed_flag() {
    let mut app = serde_json::json!({"installed": false, "state": ""});
    merge_list_state(&mut app, true, "ready");
    assert_eq!(app["installed"], true);
    assert_eq!(app["state"], "ready");
    merge_list_state(&mut app, false, "");
    assert_eq!(app["installed"], false);
}

#[test]
fn app_job_phase_tracks_the_install_steps() {
    assert_eq!(app_job_phase("$ npm install -g x", "安装应用"), "安装应用");
    assert_eq!(
        app_job_phase("Preparing model xym/gemma4_e2b_it:1.0.1 ...", "安装应用"),
        "准备模型"
    );
    assert_eq!(app_job_phase("  pull  45%  1.2 GB", "准备模型"), "准备模型");
    assert_eq!(
        app_job_phase("verifying xym/model.safetensors (sha256) ...", "准备模型"),
        "校验完整性"
    );
    assert_eq!(
        app_job_phase("assembling xym/model.safetensors from 512 parts ...", "校验完整性"),
        "校验完整性"
    );
    assert_eq!(app_job_phase("Installed xym/demo 1.0.0", "准备模型"), "完成");
    assert_eq!(
        app_job_phase("下载中 45%（1/2 字节）", "安装应用"),
        "安装应用"
    );
    assert_eq!(app_job_phase("noise", "准备模型"), "准备模型");
}

#[test]
fn lifecycle_jobs_start_with_their_own_phase() {
    assert_eq!(default_app_job_phase("准备模型"), "准备模型");
    assert_eq!(default_app_job_phase("应用配置"), "应用配置");
    assert_eq!(default_app_job_phase("安装"), "安装应用");
}

#[test]
fn app_job_status_names_the_app_and_substep() {
    let mut job = AppJobState {
        job_id: String::new(),
        verb: "准备模型".to_string(),
        phase: "准备模型".to_string(),
        percent: None,
        running: true,
        log: String::new(),
        model: Some("google/gemma-4-E2B-it:1.0.1".to_string()),
    };
    assert_eq!(
        app_job_status_text(&job, "Grok CLI", ""),
        "正在准备 Grok CLI 应用 · 模型 google/gemma-4-E2B-it:1.0.1 准备中"
    );
    job.verb = "应用配置".to_string();
    job.phase = "应用配置".to_string();
    job.model = None;
    job.log.clear();
    assert_eq!(
        app_job_status_text(&job, "Grok CLI", ""),
        "正在配置 Grok CLI 应用 · 应用配置"
    );
    job.verb = "安装".to_string();
    job.phase = "安装应用".to_string();
    assert_eq!(
        app_job_status_text(&job, "Grok CLI", ""),
        "正在安装 Grok CLI 应用 · 安装应用"
    );
    job.phase = "准备模型".to_string();
    assert_eq!(
        app_job_status_text(&job, "Grok CLI", ""),
        "正在安装 Grok CLI 应用 · 准备模型"
    );
}

#[test]
fn app_job_banner_uses_only_the_api_model_id() {
    // The banner never parses job log text for identity: a log line carrying
    // the internal bundle ref must not override the API model id, and is never
    // shown when daemon state has no model id.
    let job = AppJobState {
        job_id: String::new(),
        verb: "准备模型".to_string(),
        phase: "准备模型".to_string(),
        percent: Some(54.0),
        running: true,
        log: "Preparing model xym/gemma4_e2b_it:1.0.1 ...\n".to_string(),
        model: Some("google/gemma-4-E2B-it:1.0.1".to_string()),
    };
    assert_eq!(
        app_job_status_text(&job, "WorkBuddy", " 54%"),
        "正在准备 WorkBuddy 应用 · 模型 google/gemma-4-E2B-it:1.0.1 准备中 54%"
    );
    let without_model = AppJobState {
        model: None,
        ..job
    };
    assert_eq!(
        app_job_status_text(&without_model, "WorkBuddy", ""),
        "正在准备 WorkBuddy 应用 · 准备模型"
    );
    assert_eq!(
        app_list_model(&serde_json::json!({
            "model_bundles": [{"model": "google/gemma-4-E2B-it:1.0.1", "is_default": true}]
        }))
        .as_deref(),
        Some("google/gemma-4-E2B-it:1.0.1")
    );
}

#[test]
fn app_setup_scripts_reads_the_manifest() {
    let manifest = serde_json::json!({
        "setup": {"scripts": [
            {"key": "workbuddy", "url": "https://example.com/setup.py", "sha256": "abc123"},
            {"key": "", "url": "https://example.com/ignored.py"}
        ]}
    });
    let scripts = app_setup_scripts(&manifest);
    assert_eq!(scripts.len(), 1);
    assert_eq!(scripts[0].key, "workbuddy");
    assert_eq!(scripts[0].url, "https://example.com/setup.py");
    assert_eq!(scripts[0].sha256, "abc123");
    assert!(app_setup_scripts(&serde_json::json!({})).is_empty());
}

#[test]
fn transitional_states_and_model_ref() {
    // App lifecycle is install/prepare/configure; legacy start/stop records
    // are ignored rather than shown as a live app action.
    assert_eq!(transitional_verb("starting"), None);
    assert_eq!(transitional_verb("stopping"), None);
    assert_eq!(transitional_verb("configuring"), Some("配置"));
    assert_eq!(transitional_verb("preparing"), Some("准备"));
    assert_eq!(transitional_verb("ready"), None);
    let detail = serde_json::json!({
        "local": {"models": [{"model": "xym/demo:1.0.0"}]},
        "manifest": {"model": {"bundles": [{"model": "xym/demo:1.0.0"}]}}
    });
    assert_eq!(app_model_ref(&detail).as_deref(), Some("xym/demo:1.0.0"));
    let fallback = serde_json::json!({
        "manifest": {"model": {"bundles": [{"model": "xym/fallback:1.0.0", "default": true}]}}
    });
    assert_eq!(app_model_ref(&fallback).as_deref(), Some("xym/fallback:1.0.0"));
}

#[test]
fn a_new_action_resets_the_previous_job_verb_and_log() {
    let mut job = AppJobState {
        job_id: String::new(),
        verb: "准备模型".to_string(),
        phase: "准备模型".to_string(),
        percent: Some(50.0),
        running: false,
        log: "Preparing model x ...\n".to_string(),
        model: None,
    };
    apply_job_event(&mut job, "应用配置", "", true);
    assert_eq!(job.verb, "应用配置");
    assert_eq!(job.phase, "应用配置");
    assert!(job.log.is_empty());
    assert!(job.running);
    apply_job_event(&mut job, "应用配置", "setup workbuddy: done", true);
    assert!(job.log.contains("setup workbuddy: done"));
    apply_job_event(&mut job, "应用配置", "", false);
    assert!(!job.running);
    assert!(job.log.contains("setup workbuddy: done"));
}

#[test]
fn installer_kinds_follow_the_extension() {
    assert!(matches!(
        installer_kind("https://x/a.exe?token=1"),
        InstallerKind::Exe
    ));
    assert!(matches!(installer_kind("https://x/a.MSI"), InstallerKind::Msi));
    assert!(matches!(
        installer_kind("https://x/a.dmg#frag"),
        InstallerKind::Dmg
    ));
    assert!(matches!(installer_kind("https://x/a.pkg"), InstallerKind::Pkg));
    assert!(matches!(
        installer_kind("https://x/a.AppImage?token=1"),
        InstallerKind::AppImage
    ));
    assert!(matches!(installer_kind("https://x/a.deb"), InstallerKind::Deb));
    assert!(matches!(
        installer_kind("https://x/a.rpm#frag"),
        InstallerKind::Rpm
    ));
    assert!(matches!(
        installer_kind("https://example.com/demo"),
        InstallerKind::Page
    ));
    if cfg!(windows) {
        assert!(installer_is_runnable(InstallerKind::Exe));
        assert!(installer_is_runnable(InstallerKind::Msi));
    } else {
        assert!(!installer_is_runnable(InstallerKind::Exe));
        assert!(!installer_is_runnable(InstallerKind::Msi));
    }
    if cfg!(target_os = "linux") {
        assert!(installer_is_runnable(InstallerKind::AppImage));
        assert!(installer_is_runnable(InstallerKind::Deb));
        assert!(installer_is_runnable(InstallerKind::Rpm));
    } else {
        assert!(!installer_is_runnable(InstallerKind::AppImage));
        assert!(!installer_is_runnable(InstallerKind::Deb));
        assert!(!installer_is_runnable(InstallerKind::Rpm));
    }
    assert!(!installer_is_runnable(InstallerKind::Page));
}

#[test]
fn installer_file_names_are_sanitized() {
    assert_eq!(
        installer_file_name("https://x/WorkBuddy-5.exe?token=1", InstallerKind::Exe),
        "WorkBuddy-5.exe"
    );
    assert_eq!(
        installer_file_name("https://x/", InstallerKind::Exe),
        "installer.exe"
    );
    assert_eq!(
        installer_file_name("https://x/setup.msi", InstallerKind::Msi),
        "setup.msi"
    );
}

#[test]
fn app_last_log_reads_the_state_tail() {
    let detail = serde_json::json!({
        "local": {"last_log": ["starting demo", "setup done", 7]}
    });
    assert_eq!(
        app_last_log(&detail),
        vec!["starting demo".to_string(), "setup done".to_string()]
    );
    assert!(app_last_log(&serde_json::json!({})).is_empty());
}

#[test]
fn app_install_body_makes_the_script_decision_explicit() {
    let ran = app_install_body("1.0.0", true, true);
    assert_eq!(ran["version"], "1.0.0");
    assert_eq!(ran["install_command"], "client");
    assert_eq!(ran["client_os"], app_os_key());
    assert_eq!(ran["client_arch"], app_arch_key());
    assert_eq!(ran["force"], true);
    // Install does not start the models, so it must not carry a setup
    // selection; that belongs to the start action.
    assert!(ran.get("setup_scripts").is_none());
    assert!(ran.get("client_home").is_none());
    let skip = app_install_body("1.0.0", false, false);
    assert_eq!(skip["install_command"], "skip");
    assert_eq!(skip["client_os"], app_os_key());
    assert_eq!(skip["force"], false);
    assert!(skip.get("setup_scripts").is_none());
}

#[test]
fn local_command_uses_the_platform_shell() {
    let (program, args) = local_command("echo hi");
    if cfg!(windows) {
        assert_eq!(program, "powershell");
        assert!(args.iter().any(|a| a == "-Command"));
    } else {
        assert_eq!(program, "sh");
        assert_eq!(args[0], "-c");
    }
    assert_eq!(args.last().map(String::as_str), Some("echo hi"));
}

#[test]
fn app_install_command_is_classified() {
    assert!(is_url_command("https://example.com/demo"));
    assert!(is_url_command("  HTTP://example.com/demo "));
    assert!(!is_url_command("irm https://example.com/demo | iex"));
    assert!(!is_url_command("bash install.sh"));
    assert!(!is_url_command(""));
}

#[test]
fn default_app_bundles_selects_default_entries() {
    let manifest: Value = serde_json::from_str(
        r#"{"model":{"bundles":[
            {"model":"google/gemma:1.0.1","default":true},
            {"bundle":"a/one:1","default":true},
            {"bundle":"a/two:1","default":false},
            {"bundle":"a/three:1"}
        ]}}"#,
    )
    .unwrap();
    assert_eq!(
        default_app_bundles(&manifest),
        vec!["google/gemma:1.0.1".to_string(), "a/one:1".to_string()]
    );
    assert!(default_app_bundles(&Value::Null).is_empty());
}

#[test]
fn app_reference_matches_the_daemon_format() {
    assert_eq!(app_reference("demo", "1.0.0"), "demo:1.0.0");
    assert_eq!(app_reference("demo", ""), "demo");
}

#[test]
fn app_job_log_dedupes_and_caps() {
    let mut log = String::new();
    append_app_log(&mut log, "preparing a/one");
    append_app_log(&mut log, "preparing a/one");
    append_app_log(&mut log, "   ");
    assert_eq!(log, "preparing a/one\n");

    for i in 0..400 {
        append_app_log(&mut log, &format!("line {i}"));
    }
    assert_eq!(log.lines().count(), 300);
    assert_eq!(log.lines().last().unwrap(), "line 399");
}

#[test]
fn app_log_tail_returns_the_last_lines() {
    assert_eq!(app_log_tail("a\nb\nc\n\n", 2), vec!["b", "c"]);
    assert_eq!(app_log_tail("only", 5), vec!["only"]);
    assert!(app_log_tail("", 5).is_empty());
}

#[test]
fn log_search_filters_case_insensitively_and_counts() {
    let text = "api GET /api/v1/apps -> 404\napp install done\nNoise line\n";
    let (all, total, matched) = log_lines_matching(text, "  ");
    assert_eq!(all, text);
    assert_eq!((total, matched), (3, 3));

    let (visible, total, matched) = log_lines_matching(text, "INSTALL");
    assert_eq!(total, 3);
    assert_eq!(matched, 1);
    assert_eq!(visible, "app install done");

    let (empty, _, matched) = log_lines_matching(text, "missing");
    assert!(empty.is_empty());
    assert_eq!(matched, 0);
}

#[test]
fn settings_tolerate_missing_optional_fields() {
    let s: Settings = serde_json::from_str(r#"{"dark":true}"#).unwrap();
    assert!(s.dark);
    assert!(s.wsl_ports.is_empty());
    assert!(!s.stop_wsl);
}

#[test]
fn home_grant_uses_the_home_directory() {
    let grant = home_grant(true).expect("home directory");
    assert!(grant.write);
    assert!(std::path::Path::new(&grant.path).is_absolute());
}

#[test]
fn settings_roundtrip() {
    let s = Settings {
        dark: false,
        wsl_ports: "18000-18999".into(),
        stop_wsl: true,
        data_access: data_access::DataAccessSettings::default(),
    };
    let text = serde_json::to_string(&s).unwrap();
    let back: Settings = serde_json::from_str(&text).unwrap();
    assert!(!back.dark);
    assert_eq!(back.wsl_ports, "18000-18999");
    assert!(back.stop_wsl);
}

#[test]
fn wslconfig_replaces_managed_keys_only() {
    let text = "[wsl2]\nmemory=4GB\nnetworkingMode=nat\nswap=2GB\n\n[experimental]\nsparseVhd=true\n";
    let cfg = WslConfig {
        memory: "8GB".into(),
        processors: "8".into(),
        swap: String::new(),
        mirrored: true,
        auto_memory_reclaim: true,
    };
    let out = update_wslconfig(text, &cfg);
    assert_eq!(
        out,
        "[wsl2]\nmemory=8GB\nprocessors=8\nnetworkingMode=mirrored\nautoMemoryReclaim=gradual\n\n[experimental]\nsparseVhd=true\n"
    );
}

#[test]
fn wslconfig_appends_section_when_missing() {
    let cfg = WslConfig {
        memory: "8GB".into(),
        ..Default::default()
    };
    assert_eq!(
        update_wslconfig("", &cfg),
        "[wsl2]\nmemory=8GB\nautoMemoryReclaim=gradual\n"
    );

    let out = update_wslconfig("[experimental]\nsparseVhd=true\n", &cfg);
    assert_eq!(
        out,
        "[experimental]\nsparseVhd=true\n\n[wsl2]\nmemory=8GB\nautoMemoryReclaim=gradual\n"
    );
}

#[test]
fn wslconfig_preserves_crlf() {
    let cfg = WslConfig {
        memory: "8GB".into(),
        ..Default::default()
    };
    let out = update_wslconfig("[wsl2]\r\nmemory=4GB\r\n", &cfg);
    assert_eq!(
        out,
        "[wsl2]\r\nmemory=8GB\r\nautoMemoryReclaim=gradual\r\n"
    );
}

#[test]
fn wslconfig_empty_values_do_not_add_keys() {
    let cfg = WslConfig {
        memory: "  ".into(),
        processors: String::new(),
        swap: String::new(),
        mirrored: false,
        auto_memory_reclaim: true,
    };
    assert_eq!(
        update_wslconfig("[wsl2]\nmemory=4GB\n", &cfg),
        "[wsl2]\nautoMemoryReclaim=gradual\n"
    );
}

#[test]
fn wslconfig_reads_auto_memory_reclaim() {
    assert!(parse_wslconfig("[wsl2]\nautoMemoryReclaim=gradual\n").auto_memory_reclaim);
    assert!(!parse_wslconfig("[wsl2]\nautoMemoryReclaim=disabled\n").auto_memory_reclaim);
    // Missing key: reclaim is on by default.
    assert!(parse_wslconfig("").auto_memory_reclaim);
}

#[test]
fn capabilities_gate_chat_example() {
    assert!(capabilities_allow_chat(None));
    assert!(capabilities_allow_chat(Some(&["openai.chat".to_string()])));
    assert!(!capabilities_allow_chat(Some(&[])));
    assert!(!capabilities_allow_chat(Some(&["openai.embeddings".to_string()])));
}

#[test]
fn unload_body_offers_graceful_and_forced_modes() {
    let graceful = unload_body("flashcli-bundle/demo:1.0.0", false);
    assert_eq!(graceful["model"], "flashcli-bundle/demo:1.0.0");
    assert_eq!(graceful["wait_seconds"], 30);
    assert!(graceful.get("force").is_none());

    let forced = unload_body("flashcli-bundle/demo:1.0.0", true);
    assert_eq!(forced["force"], true);
    assert!(forced.get("wait_seconds").is_none());
}

#[test]
fn model_status_uses_scheduler_and_preload_state() {
    let payload = serde_json::json!({
        "models": [
            {
                "model": "flashcli-bundle/busy:1.0.0",
                "bundle_cached": true, "weights_cached": true, "serve": true,
                "preload": "preloaded", "resident": "busy", "active_requests": 2
            },
            {
                "model": "flashcli-bundle/preloading:1.0.0",
                "bundle_cached": true, "weights_cached": false, "serve": true,
                "preload": "preloading", "resident": "stopped"
            },
            {
                "model": "flashcli-bundle/ready:1.0.0",
                "bundle_cached": true, "weights_cached": true, "serve": true,
                "preload": "preloaded", "resident": "stopped"
            },
            {
                "model": "flashcli-bundle/starting:1.0.0",
                "bundle_cached": true, "weights_cached": true, "serve": true,
                "preload": "preloaded", "resident": "starting"
            },
            {
                "model": "flashcli-bundle/stopping:1.0.0",
                "bundle_cached": true, "weights_cached": true, "serve": true,
                "preload": "preloaded", "resident": "stopping"
            }
        ]
    });
    let rows = parse_models(&payload, None);
    assert_eq!(rows.len(), 5);
    assert_eq!(rows[0].status(), "推理中");
    assert_eq!(rows[0].active_requests, 2);
    assert!(rows[0].active());
    assert!(rows[0].loaded);
    assert_eq!(rows[1].status(), "准备中");
    assert!(rows[1].preload_in_progress());
    assert_eq!(rows[2].status(), "就绪");
    assert!(!rows[2].active());
    assert_eq!(rows[3].status(), "启动中");
    assert!(rows[3].active());
    assert_eq!(rows[4].status(), "停止中");
    assert!(rows[4].active());
    assert_eq!(state_label("busy"), "推理中");
    assert_eq!(state_label("stopping"), "停止中");
    assert_eq!(state_label("custom"), "custom");
}

#[test]
fn api_url_resolution_prefers_env_then_state_then_system() {
    let dir = std::env::temp_dir().join(format!("flashcli-api-url-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let state = dir.join("state-api-url.txt");
    let system = dir.join("system-api-url.txt");
    std::fs::write(&state, "http://127.0.0.1:18790\n").unwrap();
    std::fs::write(&system, "http://127.0.0.1:28790/\n").unwrap();

    assert_eq!(
        pick_api_url(
            Some("http://127.0.0.1:9000/".into()),
            Some(state.clone()),
            Some(system.clone())
        ),
        "http://127.0.0.1:9000"
    );
    assert_eq!(
        pick_api_url(None, Some(state.clone()), Some(system.clone())),
        "http://127.0.0.1:18790"
    );
    assert_eq!(
        pick_api_url(None, Some(dir.join("missing")), Some(system.clone())),
        "http://127.0.0.1:28790"
    );
    assert_eq!(
        pick_api_url(None, None, Some(dir.join("missing"))),
        "http://127.0.0.1:8790"
    );
    std::fs::remove_dir_all(&dir).ok();
}

#[test]
fn error_summary_keeps_the_actionable_first_line() {
    let (summary, truncated) =
        error_summary("下载权重失败：HTTP 403\n  attempts:\n  - hf: HTTP 403");
    assert_eq!(summary, "下载权重失败：HTTP 403");
    assert!(truncated);

    let (summary, truncated) = error_summary("no space left on device");
    assert_eq!(summary, "no space left on device");
    assert!(!truncated);

    let long = "x".repeat(200);
    let (summary, truncated) = error_summary(&long);
    assert!(truncated);
    assert!(summary.ends_with('…'));
    assert_eq!(summary.chars().count(), 161);
}

#[test]
fn hub_rows_match_local_rows_by_model_id() {
    let models = vec![ModelRow {
        name: "a/one-model:1.0.0".to_string(),
        bundle_ref: "a/one:1.0.0".to_string(),
        ..Default::default()
    }];
    assert!(hub_local_model(&models, "a/one-model", "1.0.0").is_some());
    assert!(hub_local_model(&models, "a/one-model", "").is_some());
    // The catalog namespace/name is the bundle repo; a matching bundle_ref is
    // still a valid display-only fallback.
    assert!(hub_local_model(&models, "a/one", "1.0.0").is_some());
    assert!(hub_local_model(&models, "b/other", "1.0.0").is_none());

    // A legacy cache row whose external id is unknown still matches through
    // its display-only bundle ref.
    let legacy = vec![ModelRow {
        name: "a/one:1.0.0".to_string(),
        bundle_ref: "a/one:1.0.0".to_string(),
        ..Default::default()
    }];
    assert!(hub_local_model(&legacy, "a/one", "1.0.0").is_some());
}

#[test]
fn cancel_endpoint_targets_the_job() {
    assert_eq!(
        cancel_endpoint("job-1").as_deref(),
        Some("/api/v1/jobs/job-1/cancel")
    );
    assert!(cancel_endpoint("").is_none());
}

#[test]
fn parse_agent_endpoint_accepts_loopback_control_file() {
    let ep = parse_agent_endpoint(
        r#"{"schema":1,"control_url":"http://127.0.0.1:45777","token":"abc","version":"1.1.3"}"#,
    )
    .unwrap();
    assert_eq!(ep.control_url, "http://127.0.0.1:45777");
    assert_eq!(ep.token, "abc");
    assert_eq!(ep.backend, None);

    let native = parse_agent_endpoint(
        r#"{"schema":1,"control_url":"http://127.0.0.1:45778","token":"abc","backend":"native"}"#,
    )
    .unwrap();
    assert_eq!(native.backend.as_deref(), Some("native"));
}

#[test]
fn parse_agent_endpoint_rejects_bad_files() {
    for raw in [
        r#"{"schema":2,"control_url":"http://127.0.0.1:1","token":"abc"}"#,
        r#"{"schema":1,"control_url":"http://example.com:1","token":"abc"}"#,
        r#"{"schema":1,"control_url":"http://127.evil.example:1","token":"abc"}"#,
        r#"{"schema":1,"control_url":"http://127.0.0.1:1","token":""}"#,
        r#"not json"#,
    ] {
        assert!(
            parse_agent_endpoint(raw).is_err(),
            "accepted invalid endpoint: {raw}"
        );
    }
}

#[test]
fn classify_agent_error_maps_structured_codes() {
    match classify_agent_error(409, r#"{"error":{"code":"BUSY","message":"busy"}}"#) {
        AgentError::Busy(message) => assert_eq!(message, "busy"),
        other => panic!("BUSY => {other:?}"),
    }
    assert!(matches!(
        classify_agent_error(409, r#"{"error":{"code":"NOT_INSTALLED","message":"missing"}}"#),
        AgentError::NotInstalled(_)
    ));
    assert!(matches!(
        classify_agent_error(501, r#"{"error":{"code":"AUTOSTART_UNSUPPORTED","message":"no"}}"#),
        AgentError::Unsupported
    ));
    assert!(matches!(
        classify_agent_error(501, r#"{"error":{"code":"REFRESH_UNSUPPORTED","message":"no"}}"#),
        AgentError::Unsupported
    ));
    assert!(matches!(
        classify_agent_error(504, r#"{"error":{"code":"TIMEOUT","message":"slow"}}"#),
        AgentError::Timeout
    ));
    assert!(matches!(
        classify_agent_error(401, r#"{"error":{"code":"UNAUTHORIZED","message":"no"}}"#),
        AgentError::Unauthorized
    ));
    assert!(matches!(
        classify_agent_error(404, "404 page not found"),
        AgentError::Unsupported
    ));
    assert!(matches!(
        classify_agent_error(500, r#"{"error":{"code":"OPERATION_FAILED","message":"boom"}}"#),
        AgentError::Failed(_)
    ));
}

#[test]
fn agent_retry_and_fallback_policy() {
    assert!(AgentError::Missing.fallback_allowed());
    assert!(AgentError::Permission.fallback_allowed());
    assert!(AgentError::Unavailable("x".into()).fallback_allowed());
    assert!(AgentError::Timeout.fallback_allowed());
    assert!(AgentError::Unsupported.fallback_allowed());

    assert!(!AgentError::Busy("x".into()).fallback_allowed());
    assert!(!AgentError::NotInstalled("x".into()).fallback_allowed());
    assert!(!AgentError::Incompatible("x".into()).fallback_allowed());
    assert!(!AgentError::Failed("x".into()).fallback_allowed());

    assert!(AgentError::Unauthorized.retryable());
    assert!(AgentError::Unavailable("x".into()).retryable());
    assert!(!AgentError::Missing.retryable());

    assert!(stop_fallback_allowed(&AgentError::Failed("x".into())));
    assert!(stop_fallback_allowed(&AgentError::Missing));
    assert!(!stop_fallback_allowed(&AgentError::Busy("x".into())));
    assert!(!stop_fallback_allowed(&AgentError::NotInstalled("x".into())));
}

#[test]
fn agent_permission_hint_names_the_group() {
    let hint = AgentError::Permission.hint();
    assert!(hint.contains("flashcli"), "hint = {hint}");
    assert!(hint.contains("重新登录"), "hint = {hint}");
}

#[test]
fn parse_storage_counts_rollup_only_for_cache_target() {
    let v = serde_json::json!({
        "areas": [
            {"name": "bundles", "bytes": 100.0, "path": "bundles"},
            {"name": "models", "bytes": 200.0, "path": "models"},
            {"name": "cache", "bytes": 10.0, "path": "cache"},
            {"name": "python", "bytes": 20.0, "path": "python"},
            {"name": "tools", "bytes": 30.0, "path": "tools"},
            {"name": "stale_models", "bytes": 40.0, "path": "stale", "rollup": true}
        ]
    });
    let (rows, total, sizes) = parse_storage(&v);
    assert_eq!(total, 360.0);
    assert!(rows.iter().any(|(name, _)| name == "旧设备模型缓存"));
    assert_eq!(cache_target_bytes(&sizes), 100.0);
}

#[test]
fn license_dialog_reads_current_code_from_device_info() {
    let set = serde_json::json!({
        "flashhub_report": {"license_code": " FH-ADMIN-0001 "}
    });
    assert_eq!(parse_license_code(&set), "FH-ADMIN-0001");
    let unset = serde_json::json!({"flashhub_report": {}});
    assert_eq!(parse_license_code(&unset), "");
    let missing = serde_json::json!({});
    assert_eq!(parse_license_code(&missing), "");
}

#[test]
fn license_settings_body_sets_and_clears_only_flashhub_license_code() {
    let body = license_settings_body(" FH-NEW-0001 ");
    assert_eq!(body["flashhub"]["license_code"], "FH-NEW-0001");
    assert!(body["flashhub"].get("license").is_none());
    let clear = license_settings_body("  ");
    assert_eq!(clear["flashhub"]["license_code"], "");
}

fn collect_painted_text(shape: &egui::Shape, out: &mut Vec<(String, egui::Rect)>) {
    match shape {
        egui::Shape::Text(text) => out.push((
            text.galley.text().to_owned(),
            // `pos` is the top-left of the galley; the galley rect is one
            // line-box per row of text, which is what the layout centers.
            egui::Rect::from_min_size(text.pos, text.galley.size()),
        )),
        egui::Shape::Vec(shapes) => {
            for shape in shapes {
                collect_painted_text(shape, out);
            }
        }
        _ => {}
    }
}

fn painted_text_rects(output: &egui::FullOutput) -> Vec<(String, egui::Rect)> {
    let mut out = Vec::new();
    for clipped in &output.shapes {
        collect_painted_text(&clipped.shape, &mut out);
    }
    out
}

fn painted_text_rect(output: &egui::FullOutput, text: &str) -> egui::Rect {
    let matches: Vec<_> = painted_text_rects(output)
        .into_iter()
        .filter(|(painted, _)| painted == text)
        .map(|(_, rect)| rect)
        .collect();
    assert_eq!(
        matches.len(),
        1,
        "expected exactly one painted {text:?}, got {matches:?}"
    );
    matches[0]
}

/// Painted rects of `text` whose vertical center falls inside the row centered
/// on `center_y`. Needed for labels that repeat in every row (action buttons,
/// the shared-weights note).
fn painted_text_in_row(
    output: &egui::FullOutput,
    text: &str,
    center_y: f32,
    row_height: f32,
) -> egui::Rect {
    let matches: Vec<_> = painted_text_rects(output)
        .into_iter()
        .filter(|(painted, rect)| {
            painted == text && (rect.center().y - center_y).abs() <= row_height / 2.0
        })
        .map(|(_, rect)| rect)
        .collect();
    assert_eq!(
        matches.len(),
        1,
        "expected exactly one {text:?} in the row at {center_y}, got {matches:?}"
    );
    matches[0]
}

/// Run a table headlessly for a few frames so the table layout has settled,
/// then return the final frame's painted shapes.
fn run_table_headless(
    ctx: &egui::Context,
    mut add_contents: impl FnMut(&mut egui::Ui),
) -> egui::FullOutput {
    let mut raw = egui::RawInput::default();
    raw.screen_rect = Some(egui::Rect::from_min_size(
        egui::Pos2::ZERO,
        egui::vec2(1200.0, 520.0),
    ));
    let mut output = None;
    for _ in 0..3 {
        output = Some(ctx.run(raw.clone(), |ctx| {
            egui::CentralPanel::default().show(ctx, |ui| add_contents(ui));
        }));
    }
    output.expect("egui ran at least once")
}

/// Assert a painted line/block is centered on `center_y`. Layout rounds to
/// sub-pixel steps, so allow less than one pixel of rounding slack.
fn assert_centered_y(rect: egui::Rect, center_y: f32, what: &str) {
    let actual = rect.center().y;
    assert!(
        (actual - center_y).abs() <= 0.51,
        "{what} should be vertically centered at {center_y}, got {actual} ({rect:?})"
    );
}

fn gib(n: f64) -> f64 {
    n * 1024.0 * 1024.0 * 1024.0
}

#[test]
fn local_table_centers_single_line_values_and_multiline_blocks() {
    let ctx = egui::Context::default();
    install_fonts(&ctx);
    let models = vec![
        // No secondary bundle-ref line: every value is a single centered line.
        ModelRow {
            name: "plain/model:1.0.0".into(),
            bundle_ref: "plain/model:1.0.0".into(),
            bundle_ready: true,
            bundle_bytes: 1024.0 * 1024.0,
            weights_ready: true,
            weights_bytes: 12.5 * 1024.0 * 1024.0,
            serve: true,
            ..Default::default()
        },
        // Two-line model name, shared weights (two lines) and an
        // over-capacity runtime cache whose marker must stay on the total line.
        ModelRow {
            name: "beta/model:2.0.0".into(),
            bundle_ref: "flashcli-bundle/beta:2.0.0".into(),
            weights_ready: true,
            weights_bytes: gib(3.5),
            weights_key: "shared-weights-key".into(),
            bundle_bytes: gib(94.9),
            runtime_bytes: gib(1.0),
            runtime_cache_bytes: gib(0.5),
            runtime_cache_capacity_bytes: gib(0.25),
            runtime_cache_over_capacity: true,
            ..Default::default()
        },
        ModelRow {
            name: "gamma/model:3.0.0".into(),
            bundle_ref: "flashcli-bundle/gamma:3.0.0".into(),
            weights_ready: true,
            weights_bytes: gib(4.0),
            weights_key: "shared-weights-key".into(),
            bundle_bytes: gib(0.5),
            ..Default::default()
        },
    ];
    let shared_weights = shared_weights_set(&models);
    assert_eq!(
        shared_weights.len(),
        1,
        "the two rows with the same weights key are marked 共享"
    );
    let baseline = |m: &ModelRow| format!("基线 {}", m.name);
    let row_height = std::cell::Cell::new(0.0f32);
    let output = run_table_headless(&ctx, |ui| {
        let height = local_row_height(ui);
        row_height.set(height);
        TableBuilder::new(ui)
            .id_salt("local_models_layout_test")
            .striped(true)
            .cell_layout(egui::Layout::left_to_right(egui::Align::Center))
            .column(Column::remainder().at_least(100.0))
            .column(Column::exact(104.0))
            .column(Column::exact(LOCAL_TOTAL_COLUMN_WIDTH))
            .column(Column::exact(64.0))
            .header(26.0, |mut header| {
                for title in ["模型", "权重", "合计", "状态"] {
                    header.col(|ui| {
                        ui.strong(title);
                    });
                }
            })
            .body(|mut body| {
                for m in &models {
                    body.row(height, |mut row| {
                        row.col(|ui| {
                            model_name_cell(ui, m);
                        });
                        row.col(|ui| {
                            weights_cell(ui, m, shared_weights.contains(m.weights_key.as_str()));
                        });
                        row.col(|ui| {
                            total_cell(ui, m);
                        });
                        row.col(|ui| {
                            ui.label(baseline(m));
                        });
                    });
                }
            });
    });
    let row_height = row_height.get();
    assert!(row_height >= 46.0, "existing compact row height is kept");

    // A plain single-line label in the same centered cell layout defines
    // the vertical center of its row.
    for m in &models {
        let center = painted_text_rect(&output, &baseline(m)).center().y;
        let row_top = center - row_height / 2.0;
        let row_bottom = center + row_height / 2.0;

        // 合计: the value is a single centered line even when the runtime
        // cache is over capacity.
        let total_text = fmt_bytes(m.total_bytes());
        let total_rect = painted_text_in_row(&output, &total_text, center, row_height);
        assert_centered_y(total_rect, center, "合计 total value");
        let markers = painted_text_rects(&output)
            .into_iter()
            .filter(|(text, rect)| {
                text == "超限" && (rect.center().y - center).abs() <= row_height / 2.0
            })
            .map(|(_, rect)| rect)
            .collect::<Vec<_>>();
        if m.runtime_cache_over_capacity {
            assert_eq!(total_text, "99.9 GiB", "exercise a wide total value");
            assert_eq!(markers.len(), 1, "over-capacity row shows one 超限 marker");
            let badge = markers[0];
            assert_centered_y(badge, center, "over-capacity marker");
            assert!(
                badge.left() >= total_rect.right() - 0.01,
                "marker should follow the total on the same line: total {total_rect:?} badge {badge:?}"
            );
            assert!(
                badge.right() - total_rect.left() <= LOCAL_TOTAL_COLUMN_WIDTH + 0.51,
                "total plus marker must fit the 合计 column: total {total_rect:?} badge {badge:?}"
            );
        } else {
            assert!(markers.is_empty(), "only over-capacity rows show 超限");
        }

        // Model name plus optional bundle-ref note: the whole block is centered.
        let primary = painted_text_in_row(&output, &m.name, center, row_height);
        let model_block = if m.bundle_ref != m.name {
            let note = painted_text_in_row(&output, &m.bundle_ref, center, row_height);
            assert!(
                note.top() >= primary.bottom() - 0.01,
                "bundle ref should be the second line under the model name"
            );
            primary.union(note)
        } else {
            primary
        };
        assert_centered_y(model_block, center, "model name block");
        assert!(
            model_block.top() >= row_top - 0.51 && model_block.bottom() <= row_bottom + 0.51,
            "model block {model_block:?} should fit row {row_top}..{row_bottom}"
        );

        // Weight value plus optional shared note: the whole block is centered.
        let weight = painted_text_in_row(&output, &fmt_bytes(m.weights_bytes), center, row_height);
        let weights_block = if shared_weights.contains(m.weights_key.as_str()) {
            let shared = painted_text_in_row(&output, "共享", center, row_height);
            assert!(
                shared.top() >= weight.bottom() - 0.01,
                "shared note should be the second line under the weight"
            );
            weight.union(shared)
        } else {
            weight
        };
        assert_centered_y(weights_block, center, "weights block");
        assert!(
            weights_block.top() >= row_top - 0.51 && weights_block.bottom() <= row_bottom + 0.51,
            "weights block {weights_block:?} should fit row {row_top}..{row_bottom}"
        );
    }
}

#[test]
fn hub_table_centers_version_block_and_action_group() {
    let ctx = egui::Context::default();
    install_fonts(&ctx);
    let rows = vec![
        HubRepo {
            namespace: "demo".into(),
            name: "three-line".into(),
            model_name: "demo/three-line-model".into(),
            platform: String::new(),
            tags: vec!["text".into(), "vision".into()],
            version: "1.2.3".into(),
            versions: 12,
            downloads: 123,
            updated: "2026-12-01".into(),
            hardware: Vec::new(),
        },
        HubRepo {
            namespace: "demo".into(),
            name: "single-line".into(),
            model_name: "demo/single-line-model".into(),
            platform: String::new(),
            tags: vec!["audio".into()],
            version: String::new(),
            versions: 0,
            downloads: 0,
            updated: String::new(),
            hardware: Vec::new(),
        },
        HubRepo {
            namespace: "demo".into(),
            name: "count-only".into(),
            model_name: "demo/count-only-model".into(),
            platform: String::new(),
            tags: vec!["embedding".into()],
            version: String::new(),
            versions: 3,
            downloads: 0,
            updated: String::new(),
            hardware: Vec::new(),
        },
        // Metadata that overflows the fixed-width version column: it is elided
        // to one line (full text on hover) and must not shift the 3-line block
        // or grow the row.
        HubRepo {
            namespace: "demo".into(),
            name: "long-meta".into(),
            model_name: "demo/long-meta-model".into(),
            platform: String::new(),
            tags: vec!["rerank".into()],
            version: "2.0.0".into(),
            versions: 5,
            downloads: 123_456_789,
            updated: "2026-12-01 12:00:00 +08:00 (catalog revision 9f3a7c2d1e)".into(),
            hardware: Vec::new(),
        },
    ];
    let action_label = "测试动作";
    let row_heights = std::cell::RefCell::new(Vec::new());
    let output = run_table_headless(&ctx, |ui| {
        let heights: Vec<f32> = rows.iter().map(|r| hub_row_height(ui, r)).collect();
        *row_heights.borrow_mut() = heights.clone();
        TableBuilder::new(ui)
            .id_salt("hub_repos_layout_test")
            .striped(true)
            .cell_layout(egui::Layout::left_to_right(egui::Align::Center))
            .column(Column::remainder())
            .column(Column::exact(160.0))
            .column(Column::exact(HUB_VERSION_COLUMN_WIDTH))
            .column(Column::exact(260.0))
            .header(26.0, |mut header| {
                for title in ["模型", "分类", "版本", "操作"] {
                    header.col(|ui| {
                        ui.strong(title);
                    });
                }
            })
            .body(|mut body| {
                for (r, height) in rows.iter().zip(heights) {
                    body.row(height, |mut row| {
                        row.col(|ui| {
                            // Same labels as the real table: the remainder
                            // name column extends, the exact tags column elides
                            // with hover; neither is hard-clipped.
                            let label = if r.model_name.is_empty() {
                                format!("{}/{}", r.namespace, r.name)
                            } else {
                                r.model_name.clone()
                            };
                            ui.label(egui::RichText::new(&label).monospace());
                        });
                        row.col(|ui| {
                            ui.label(egui::RichText::new(r.tags.join(" ")).small());
                        });
                        row.col(|ui| {
                            hub_version_cell(ui, r);
                        });
                        row.col(|ui| {
                            centered_action_row(ui, |ui| {
                                let copy_id = format!("copy-test-{}", r.name);
                                table_copy_button(ui, &copy_id, "复制", &r.model_name, "");
                                table_button(ui, action_label);
                            });
                        });
                    });
                }
            });
    });
    let row_heights = row_heights.into_inner();
    assert_eq!(row_heights.len(), rows.len());
    assert!(
        row_heights.iter().all(|height| *height >= 50.0),
        "existing compact row height is kept"
    );

    for (index, r) in rows.iter().enumerate() {
        let row_height = row_heights[index];
        let center = painted_text_rect(&output, &r.model_name).center().y;
        let row_top = center - row_height / 2.0;
        let row_bottom = center + row_height / 2.0;
        // Single-line tags stay centered too (long tags are not wrapped or clipped).
        assert_centered_y(
            painted_text_rect(&output, &r.tags.join(" ")),
            center,
            "tags",
        );
        // Every action button and its label sit on the row's vertical center.
        let copy = painted_text_in_row(&output, "复制", center, row_height);
        let action = painted_text_in_row(&output, action_label, center, row_height);
        assert_centered_y(copy, center, "copy button label");
        assert_centered_y(action, center, "action button label");
        assert!(
            copy.right() <= action.left() + 0.01,
            "copy button should stay left of the action button"
        );
        for rendered in [copy, action] {
            assert!(
                rendered.top() >= row_top - 0.51 && rendered.bottom() <= row_bottom + 0.51,
                "action text {rendered:?} should fit the row"
            );
        }
    }

    // 3-line version block: monospace version, count note, metadata note.
    let mono = painted_text_rect(&output, "1.2.3");
    let count = painted_text_rect(&output, "共 12 个版本");
    let meta = painted_text_rect(&output, "123 次下载 · 更新 2026-12-01");
    assert!(
        mono.bottom() <= count.top() + 0.01,
        "version should sit above the version count"
    );
    assert!(
        count.bottom() <= meta.top() + 0.01,
        "version count should sit above the metadata note"
    );
    let block = mono.union(count).union(meta);
    let row0_center = painted_text_rect(&output, &rows[0].model_name).center().y;
    let row0_height = row_heights[0];
    assert_centered_y(block, row0_center, "3-line version block");
    assert!(
        block.top() >= row0_center - row0_height / 2.0 - 0.51
            && block.bottom() <= row0_center + row0_height / 2.0 + 0.51,
        "3-line version block {block:?} must fit the {row0_height}px row centered at {row0_center}"
    );

    // Shorter version states are centered as well.
    let dash = painted_text_rect(&output, "—");
    let row1_center = painted_text_rect(&output, &rows[1].model_name).center().y;
    assert_centered_y(dash, row1_center, "missing-version placeholder");
    let only_count = painted_text_rect(&output, "3 个版本");
    let row2_center = painted_text_rect(&output, &rows[2].model_name).center().y;
    assert_centered_y(only_count, row2_center, "version-count-only line");

    // The version column is an exact (clipping) column: long metadata is
    // shortened to one elided line with the full text on hover, so the block
    // keeps three lines, stays centered and does not grow or clip the row.
    let long_meta =
        "123456789 次下载 · 更新 2026-12-01 12:00:00 +08:00 (catalog revision 9f3a7c2d1e)";
    let elided = painted_text_rect(&output, long_meta);
    let count_height = painted_text_rect(&output, "共 5 个版本").height();
    assert!(
        (elided.height() - count_height).abs() <= 0.51,
        "long metadata should stay on one line in the clipping column: {elided:?}"
    );
    let long_block = painted_text_rect(&output, "2.0.0")
        .union(painted_text_rect(&output, "共 5 个版本"))
        .union(elided);
    let row3_center = painted_text_rect(&output, &rows[3].model_name).center().y;
    let row3_height = row_heights[3];
    assert_eq!(
        row3_height, row0_height,
        "three lines keep the same row height"
    );
    assert_centered_y(long_block, row3_center, "elided version block");
    assert!(
        long_block.top() >= row3_center - row3_height / 2.0 - 0.51
            && long_block.bottom() <= row3_center + row3_height / 2.0 + 0.51,
        "elided version block {long_block:?} must fit the {row3_height}px row centered at {row3_center}"
    );
}

#[test]
fn device_refresh_compares_previous_and_new_ids() {
    let same = serde_json::json!({"device_id": "flc_abc"});
    assert!(!device_id_changed("flc_abc", &same));
    assert!(device_id_changed("flc_old", &same));
    assert!(device_id_changed("", &same));
    assert!(!device_id_changed("flc_abc", &serde_json::json!({})));
    assert!(!device_id_changed("flc_abc", &serde_json::json!({"device_id": ""})));
}
