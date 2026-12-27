use std::{env, path::PathBuf, process::Command};

fn main() {
    println!("cargo:rerun-if-changed=src/Scanner.swift");
    println!("cargo:rerun-if-changed=src/ShellBar.swift");
    println!("cargo:rerun-if-changed=src/BarShows.swift");
    println!("cargo:rerun-if-changed=src/BarIcons.swift");
    println!("cargo:rerun-if-changed=src/Discovery.swift");
    println!("cargo:rerun-if-changed=src/Microphone.swift");
    println!("cargo:rerun-if-changed=src/Camera.swift");
    println!("cargo:rerun-if-changed=src/SaveFile.swift");
    println!("cargo:rerun-if-changed=src/OpenFiles.swift");
    let macos = env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("macos");
    if !macos && env::var("CARGO_CFG_TARGET_OS").as_deref() != Ok("ios") {
        return;
    }
    let target = env::var("TARGET").unwrap();
    let simulator = target.ends_with("-sim") || target.starts_with("x86_64");
    let sdk = if macos {
        "macosx"
    } else if simulator {
        "iphonesimulator"
    } else {
        "iphoneos"
    };
    let arch = if target.starts_with("aarch64") {
        "arm64"
    } else {
        "x86_64"
    };
    let swift_target = if macos {
        format!("{arch}-apple-macosx13.0")
    } else {
        format!(
            "{arch}-apple-ios16.0{}",
            if simulator { "-simulator" } else { "" }
        )
    };
    let output = Command::new("xcrun")
        .args(["--sdk", sdk, "--show-sdk-path"])
        .output()
        .expect("Xcode SDK");
    assert!(output.status.success(), "Xcode iOS SDK is required");
    let sdk_path = String::from_utf8(output.stdout).unwrap().trim().to_owned();
    let out = PathBuf::from(env::var_os("OUT_DIR").unwrap());
    let mut compiler = Command::new("xcrun");
    compiler.args([
        "--sdk",
        sdk,
        "swiftc",
        "-swift-version",
        "5",
        "-parse-as-library",
        "-emit-library",
        "-static",
        "-O",
        "-target",
        &swift_target,
        "-sdk",
        &sdk_path,
        "src/Microphone.swift",
        "src/Camera.swift",
    ]);
    if macos {
        compiler.args([
            "src/SaveFile.swift",
            "src/OpenFiles.swift",
            "src/Discovery.swift",
        ]);
        println!("cargo:rustc-link-lib=framework=AppKit");
        println!("cargo:rustc-link-arg=-Wl,-rpath,/usr/lib/swift");
    } else {
        compiler.args([
            "src/Scanner.swift",
            "src/Discovery.swift",
            "src/ShellBar.swift",
            "src/BarShows.swift",
            "src/BarIcons.swift",
        ]);
        // What `#available` calls: clang links it itself, rustc's linking not.
        let output = Command::new("xcrun")
            .args(["--sdk", sdk, "clang", "-print-resource-dir"])
            .output()
            .expect("clang");
        assert!(output.status.success(), "Xcode's clang is required");
        let resources = String::from_utf8(output.stdout).unwrap();
        println!(
            "cargo:rustc-link-search=native={}/lib/darwin",
            resources.trim()
        );
        println!(
            "cargo:rustc-link-lib=static:-bundle=clang_rt.{}",
            if simulator { "iossim" } else { "ios" }
        );
    }
    let status = compiler
        .arg("-o")
        .arg(out.join("libvandra_mobile.a"))
        .status()
        .expect("Swift compiler");
    assert!(status.success(), "Could not build the native scanner");
    println!("cargo:rustc-link-search=native={}", out.display());
    println!("cargo:rustc-link-search=native={sdk_path}/usr/lib/swift");
    println!("cargo:rustc-link-lib=static=vandra_mobile");
    for framework in [
        "UIKit",
        "VisionKit",
        "AVFoundation",
        "CoreImage",
        "ImageIO",
        "Foundation",
        "Network",
    ] {
        if !macos || !["UIKit", "VisionKit"].contains(&framework) {
            println!("cargo:rustc-link-lib=framework={framework}");
        }
    }
    for library in [
        "swiftCore",
        "swiftFoundation",
        "swiftDispatch",
        "swiftObjectiveC",
        "swift_Concurrency",
    ] {
        println!("cargo:rustc-link-lib={library}");
    }
}
