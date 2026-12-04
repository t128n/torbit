use std::env;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

pub fn installed_exe_path() -> Result<PathBuf, String> {
    #[cfg(target_os = "windows")]
    {
        let base = env::var("LOCALAPPDATA")
            .or_else(|_| env::var("USERPROFILE").map(|h| format!("{h}\\.local\\share")))
            .map_err(|_| "cannot determine install directory".to_string())?;
        Ok(PathBuf::from(base).join("Torbit").join("Bridge").join("bin").join("torbit-bridge.exe"))
    }
    #[cfg(not(target_os = "windows"))]
    {
        let home = env::var("HOME").map_err(|_| "HOME is not set".to_string())?;
        Ok(PathBuf::from(home).join(".local").join("share").join("bin").join("torbit-bridge"))
    }
}

#[cfg(target_os = "macos")]
fn launch_agent_path() -> Result<PathBuf, String> {
    let home = env::var("HOME").map_err(|_| "HOME is not set".to_string())?;
    Ok(PathBuf::from(home)
        .join("Library")
        .join("LaunchAgents")
        .join("dev.torbit.bridge.plist"))
}

#[cfg(target_os = "linux")]
fn autostart_desktop_path() -> Result<PathBuf, String> {
    let cfg = env::var("XDG_CONFIG_HOME")
        .ok()
        .filter(|s| !s.trim().is_empty())
        .map(PathBuf::from)
        .or_else(|| env::var("HOME").ok().map(|h| PathBuf::from(h).join(".config")))
        .ok_or_else(|| "cannot determine XDG config dir".to_string())?;
    Ok(cfg.join("autostart").join("torbit-bridge.desktop"))
}

pub fn is_installed() -> bool {
    let Ok(exe) = installed_exe_path() else {
        return false;
    };
    if !exe.exists() {
        return false;
    }
    #[cfg(target_os = "macos")]
    {
        launch_agent_path().is_ok_and(|p| p.exists())
    }
    #[cfg(target_os = "linux")]
    {
        autostart_desktop_path().is_ok_and(|p| p.exists())
    }
    #[cfg(target_os = "windows")]
    {
        Command::new("schtasks.exe")
            .args(["/Query", "/TN", "Torbit Bridge"])
            .output()
            .is_ok_and(|o| o.status.success())
    }
}

fn copy_self_to(dest: &Path) -> Result<(), String> {
    let current = env::current_exe().map_err(|e| format!("locate current exe: {e}"))?;
    if let Some(parent) = dest.parent() {
        fs::create_dir_all(parent).map_err(|e| format!("create {}: {e}", parent.display()))?;
    }
    let same = fs::canonicalize(&current).ok() == fs::canonicalize(dest).ok();
    if same {
        return Ok(());
    }
    let tmp = dest.with_extension("tmp");
    fs::copy(&current, &tmp).map_err(|e| format!("copy to {}: {e}", tmp.display()))?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(&tmp, fs::Permissions::from_mode(0o755));
    }
    fs::rename(&tmp, dest).map_err(|e| {
        let _ = fs::remove_file(&tmp);
        format!("install {}: {e}", dest.display())
    })?;
    Ok(())
}

pub fn install_self() -> Result<PathBuf, String> {
    let dest = installed_exe_path()?;
    copy_self_to(&dest)?;

    #[cfg(target_os = "macos")]
    {
        let plist = launch_agent_path()?;
        if let Some(parent) = plist.parent() {
            fs::create_dir_all(parent).map_err(|e| format!("create {}: {e}", parent.display()))?;
        }
        let body = format!(
            "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n\
             <!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n\
             <plist version=\"1.0\">\n\
             <dict>\n\
               <key>Label</key>\n\
               <string>dev.torbit.bridge</string>\n\
               <key>ProgramArguments</key>\n\
               <array>\n\
                 <string>{}</string>\n\
               </array>\n\
               <key>RunAtLoad</key>\n\
               <true/>\n\
             </dict>\n\
             </plist>\n",
            dest.display()
        );
        fs::write(&plist, body).map_err(|e| format!("write {}: {e}", plist.display()))?;
        let _ = Command::new("launchctl")
            .args(["unload", "-w"])
            .arg(&plist)
            .output();
        let out = Command::new("launchctl")
            .args(["load", "-w"])
            .arg(&plist)
            .output()
            .map_err(|e| format!("launchctl load: {e}"))?;
        if !out.status.success() {
            let err = String::from_utf8_lossy(&out.stderr);
            if !err.trim().is_empty() {
                return Err(format!("launchctl load failed: {}", err.trim()));
            }
        }
    }

    #[cfg(target_os = "linux")]
    {
        let desktop = autostart_desktop_path()?;
        if let Some(parent) = desktop.parent() {
            fs::create_dir_all(parent).map_err(|e| format!("create {}: {e}", parent.display()))?;
        }
        let body = format!(
            "[Desktop Entry]\nType=Application\nName=Torbit Mail Bridge\nExec={}\nX-GNOME-Autostart-enabled=true\n",
            dest.display()
        );
        fs::write(&desktop, body).map_err(|e| format!("write {}: {e}", desktop.display()))?;
    }

    #[cfg(target_os = "windows")]
    {
        let tr = format!("\"{}\"", dest.display());
        let out = Command::new("schtasks.exe")
            .args(["/Create", "/TN", "Torbit Bridge", "/SC", "ONLOGON", "/TR", &tr, "/F"])
            .output()
            .map_err(|e| format!("schtasks: {e}"))?;
        if !out.status.success() {
            return Err(format!(
                "schtasks failed: {}",
                String::from_utf8_lossy(&out.stderr).trim()
            ));
        }
    }

    Ok(dest)
}

pub fn uninstall_self() -> Result<(), String> {
    #[cfg(target_os = "macos")]
    {
        if let Ok(plist) = launch_agent_path() {
            if plist.exists() {
                let _ = Command::new("launchctl")
                    .args(["unload", "-w"])
                    .arg(&plist)
                    .output();
                fs::remove_file(&plist).map_err(|e| format!("remove {}: {e}", plist.display()))?;
            }
        }
    }

    #[cfg(target_os = "linux")]
    {
        if let Ok(desktop) = autostart_desktop_path() {
            if desktop.exists() {
                fs::remove_file(&desktop).map_err(|e| format!("remove {}: {e}", desktop.display()))?;
            }
        }
    }

    #[cfg(target_os = "windows")]
    {
        let _ = Command::new("schtasks.exe")
            .args(["/Delete", "/TN", "Torbit Bridge", "/F"])
            .output();
    }

    if let Ok(dest) = installed_exe_path() {
        if dest.exists() {
            fs::remove_file(&dest).map_err(|e| format!("remove {}: {e}", dest.display()))?;
        }
    }

    Ok(())
}
