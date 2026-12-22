; torbit NSIS installer.
;
; Replaces windows/install.ps1 and windows/uninstall.ps1 with a single
; torbit-setup-windows-x86_64-<version>.exe that handles fresh installs,
; in-place upgrades, and uninstalls (with an Add/Remove Programs entry).
;
; Build with:
;   makensis /DVERSION=0.6.0+6 /DORBIT_EXE=path\to\orbit.exe windows\installer\torbit.nsi
;
; See docs/reference/scripts.md for the full command-line reference (wizard
; fields and /SILENT options) and docs/guides/upgrade.md for upgrade/rollback
; behavior.
;
; Helper functions below take their inputs via Push (in the order listed in
; the doc comment) and return at most one value via Push; they do not
; preserve the caller's $0-$9/$R0-$R9, matching ordinary NSIS convention.
; Functions reachable from the uninstaller (un.onInit, UninstPage callbacks,
; Section "Uninstall") must not Call a function outside that set - NSIS
; compiles the uninstaller as a separate unit and refuses such calls - so
; this script never shares helper Functions across that boundary and inlines
; the uninstaller's own small amount of logic instead.

!ifndef VERSION
  !error "Pass /DVERSION=<version> (for example 0.6.0+6)"
!endif
!ifndef ORBIT_EXE
  !error "Pass /DORBIT_EXE=<path to orbit.exe>"
!endif

; Treat every compiler warning as an error so a mistake here (an undefined
; variable reference, an unreachable label, ...) fails the build instead of
; shipping silently.
!pragma warning error "all"

; Built as a 32-bit (x86) installer, like stock NSIS from nsis.sourceforge.io
; (the official Windows build ships no 64-bit stubs; only unofficial forks do).
; It still installs orbit.exe as a native 64-bit application: $PROGRAMFILES64,
; SetRegView 64, and the explicit 64-bit-Windows check in .onInit below make
; sure of that, and every path under %windir%\system32 goes through
; $WINDIR\sysnative so the WOW64 file-system redirector doesn't quietly hand
; this 32-bit process the 32-bit sc.exe/icacls.exe from SysWOW64 instead.
Unicode true
Target x86-unicode

!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"
!include "WordFunc.nsh"
!include "StrFunc.nsh"
!include "x64.nsh"

;
; Every message box also goes to $TEMP\torbit-setup.log, and /SD keeps a silent
; (/S) run from blocking on a dialog nobody can click.
!macro TorbitMessage FLAGS TEXT
  Push $9
  FileOpen $9 "$TEMP\torbit-setup.log" a
  FileSeek $9 0 END
  FileWrite $9 `${TEXT}$\r$\n`
  FileClose $9
  Pop $9
  MessageBox ${FLAGS} `${TEXT}` /SD IDOK
!macroend

; Waits up to 60s for service NAME to reach STATE: "STOPPED", or "GONE" for
; no longer registered. sc.exe stop/delete only request the change and return
; at once, so replacing orbit.exe or re-registering right after them races the
; service. Clobbers $R0-$R4. Inline (no Call) so the uninstaller can use it.
!macro TorbitWaitService NAME STATE
  !define _TWS_ID ${__LINE__}
  StrCpy $R0 0
  _tws_loop_${_TWS_ID}:
    nsExec::ExecToStack '"$WINDIR\sysnative\sc.exe" query "${NAME}"'
    Pop $R1
    Pop $R2
    ${If} $R1 <> 0
      Goto _tws_done_${_TWS_ID}
    ${EndIf}
    ${If} "${STATE}" == "STOPPED"
      ; Find "STOPPED" in the sc.exe output.
      StrLen $R3 $R2
      StrCpy $R4 0
      _tws_scan_${_TWS_ID}:
        ${If} $R4 >= $R3
          Goto _tws_wait_${_TWS_ID}
        ${EndIf}
        StrCpy $R1 $R2 7 $R4
        ${If} $R1 == "STOPPED"
          Goto _tws_done_${_TWS_ID}
        ${EndIf}
        IntOp $R4 $R4 + 1
        Goto _tws_scan_${_TWS_ID}
    ${EndIf}
    _tws_wait_${_TWS_ID}:
    IntOp $R0 $R0 + 1
    ${If} $R0 >= 120
      DetailPrint "Timed out waiting for ${NAME} to reach ${STATE}"
      Goto _tws_done_${_TWS_ID}
    ${EndIf}
    Sleep 500
    Goto _tws_loop_${_TWS_ID}
  _tws_done_${_TWS_ID}:
  !undef _TWS_ID
!macroend


${StrLoc}
${StrRep}
${StrTrimNewLines}

Name "Torbit"
; makensis resolves a relative OutFile against this script's directory, not the caller's
; working directory, so callers pass an absolute /DOUTFILE.
!ifdef OUTFILE
  OutFile "${OUTFILE}"
!else
  OutFile "torbit-setup-windows-x86_64-${VERSION}.exe"
!endif
InstallDir "$PROGRAMFILES64\Torbit"
InstallDirRegKey HKLM "Software\Torbit" "InstallDir"
RequestExecutionLevel admin
ShowInstDetails show
ShowUninstDetails show
SetCompressor /SOLID lzma

VIProductVersion "0.0.0.0"
VIAddVersionKey "ProductName" "Torbit"
VIAddVersionKey "CompanyName" "torbit"
VIAddVersionKey "FileDescription" "Torbit setup"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "Apache-2.0"

!define ORBIT_SERVICE_NAME_DEFAULT "Orbit"
!define UNINSTALL_REGKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Torbit"
!define TORBIT_REGKEY "Software\Torbit"
; CRYPT_STRING_BASE64 | CRYPT_STRING_NOCRLF
!define CRYPT_STRING_BASE64_NOCRLF 0x40000001

;--------------------------------
; Variables

Var DataDir
Var ServiceName
Var Account
Var Password
Var ConfigPath
Var ConfigExists
Var IsUpgrade
Var OldVersion
Var CmdLineRaw
Var CmdLinePadded

; /OPTION values parsed from the command line (empty string = not given)
Var OptConfig
Var OptOrigin
Var OptBind
Var OptPort
Var OptProxies
Var OptGithubUrl
Var OptBridge
Var OptAccount
Var OptPassword
Var OptServiceName
Var OptNoStart
Var OptAllowDowngrade
Var OptRemoveData

; Wizard answers (installer)
Var Origin
Var Bind
Var Port
Var Proxies
Var GithubUrl
Var BridgeEnabled

Var AppKeyPath
Var AppKeyGenerated
Var PreviousExeExisted
Var DowngradeAllowed

; nsDialogs controls
Var Dialog
Var hDowngradeCheck
Var hOrigin
Var hBind
Var hPort
Var hProxies
Var hGithubUrl
Var hBridge
Var hAccount
Var hPassword
Var hRemoveDataCheck

;--------------------------------
; MUI2 interface settings

!define MUI_ABORTWARNING
!define MUI_UNABORTWARNING

!insertmacro MUI_PAGE_WELCOME

; These are plain "Page custom" pages, not pages generated by an MUI_PAGE_*
; macro, so each one's own Show function checks whether to skip it (Abort
; before creating any dialog) instead of using MUI's
; MUI_PAGE_CUSTOMFUNCTION_PRE hook, which only built-in MUI pages consume.
Page custom PageUpgradeSummaryShow PageUpgradeSummaryLeave

!define MUI_PAGE_CUSTOMFUNCTION_PRE PageDirectoryPre
!insertmacro MUI_PAGE_DIRECTORY

Page custom PageConfigShow PageConfigLeave

Page custom PageAccountShow PageAccountLeave

!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_WELCOME
UninstPage custom un.PageConfirmShow un.PageConfirmLeave
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_UNPAGE_FINISH

!insertmacro MUI_LANGUAGE "English"

;--------------------------------
; Shared helper functions (installer only; see the file header comment about
; the installer/uninstaller boundary)

; Input: a "<upstream>+<overlay>" version string.
; Output: the same version with "+" mapped to "." so WordFunc's
; VersionCompare compares the overlay number as a numeric component instead
; of a lexicographic suffix.
Function ComparableVersion
  Pop $0
  ${StrRep} $0 $0 "+" "."
  Push $0
FunctionEnd

; Input: path, name.
; Output: the value (SetErrors and "" when the key is absent).
; Reads one setting from an env file using orbit's own rules: KEY=VALUE, an
; optional leading "export ", matching single/double quotes around the value
; stripped, a leading UTF-8 BOM character tolerated. The last occurrence
; wins.
Function GetEnvFileValue
  Pop $1 ; name
  Pop $0 ; path

  StrCpy $4 "" ; found value so far
  ClearErrors
  FileOpen $2 $0 r
  IfErrors envfile_done

  ; Skip a leading UTF-8 byte order mark (EF BB BF) at the byte level: FileRead
  ; decodes using the system ANSI code page, which would turn those bytes
  ; into unpredictable garbage characters rather than something comparable.
  FileReadByte $2 $6
  FileReadByte $2 $7
  FileReadByte $2 $8
  ${If} $6 = 0xEF
  ${AndIf} $7 = 0xBB
  ${AndIf} $8 = 0xBF
    ; already positioned after the BOM
  ${Else}
    FileSeek $2 0 SET
  ${EndIf}

  envfile_loop:
    ClearErrors
    FileRead $2 $3
    IfErrors envfile_close
    ${StrTrimNewLines} $3 $3
    trim_leading:
      StrCpy $6 $3 1
      ${If} $6 == " "
      ${OrIf} $6 == "$\t"
        StrCpy $3 $3 "" 1
        Goto trim_leading
      ${EndIf}
    trim_trailing:
      StrCpy $6 $3 1 -1
      ${If} $6 == " "
      ${OrIf} $6 == "$\t"
        StrCpy $3 $3 -1
        Goto trim_trailing
      ${EndIf}
    StrCpy $6 $3 1
    ${If} $3 == ""
    ${OrIf} $6 == "#"
      Goto envfile_loop
    ${EndIf}
    StrCpy $7 $3 7
    ${If} $7 == "export "
      StrCpy $3 $3 "" 7
      trim_after_export:
        StrCpy $6 $3 1
        ${If} $6 == " "
        ${OrIf} $6 == "$\t"
          StrCpy $3 $3 "" 1
          Goto trim_after_export
        ${EndIf}
    ${EndIf}
    ${StrLoc} $5 $3 "=" ">"
    ${If} $5 == ""
      Goto envfile_loop
    ${EndIf}
    StrCpy $6 $3 $5
    key_trim_trailing:
      StrCpy $7 $6 1 -1
      ${If} $7 == " "
      ${OrIf} $7 == "$\t"
        StrCpy $6 $6 -1
        Goto key_trim_trailing
      ${EndIf}
    ${If} $6 != $1
      Goto envfile_loop
    ${EndIf}
    IntOp $5 $5 + 1
    StrCpy $3 $3 "" $5
    value_trim_leading:
      StrCpy $6 $3 1
      ${If} $6 == " "
      ${OrIf} $6 == "$\t"
        StrCpy $3 $3 "" 1
        Goto value_trim_leading
      ${EndIf}
    value_trim_trailing:
      StrCpy $6 $3 1 -1
      ${If} $6 == " "
      ${OrIf} $6 == "$\t"
        StrCpy $3 $3 -1
        Goto value_trim_trailing
      ${EndIf}
    StrLen $6 $3
    ${If} $6 >= 2
      StrCpy $8 $3 1
      StrCpy $9 $3 1 -1
      ${If} $8 == '"'
      ${AndIf} $9 == '"'
        StrCpy $3 $3 -1 1
      ${ElseIf} $8 == "'"
      ${AndIf} $9 == "'"
        StrCpy $3 $3 -1 1
      ${EndIf}
    ${EndIf}
    StrCpy $4 $3
    Goto envfile_loop

  envfile_close:
    FileClose $2

  envfile_done:
  ${If} $4 == ""
    SetErrors
  ${EndIf}
  Push $4
FunctionEnd

; Input: content, path.
; No output (SetErrors on failure).
; Writes content as UTF-8 without a byte order mark. NSIS's own FileWrite
; instruction converts to the system ANSI code page, which would corrupt
; anything outside it, so this goes through WideCharToMultiByte and a raw
; WriteFile instead.
Function WriteUtf8NoBom
  Pop $1 ; path
  Pop $0 ; content

  StrLen $2 $0
  System::Call 'kernel32::WideCharToMultiByte(i 65001, i 0, w r0, i r2, i 0, i 0, i 0, i 0) i .r3'
  ${If} $3 <= 0
    SetErrors
    Return
  ${EndIf}
  System::Alloc $3
  Pop $4
  ${If} $4 = 0
    SetErrors
    Return
  ${EndIf}
  System::Call 'kernel32::WideCharToMultiByte(i 65001, i 0, w r0, i r2, i r4, i r3, i 0, i 0) i .r5'
  ${If} $5 <= 0
    System::Free $4
    SetErrors
    Return
  ${EndIf}
  FileOpen $6 $1 w
  ${If} $6 == ""
    System::Free $4
    SetErrors
    Return
  ${EndIf}
  System::Call 'kernel32::WriteFile(i r6, i r4, i r3, *i .r7, i 0) i .r5'
  FileClose $6
  System::Free $4
  ${If} $5 = 0
    SetErrors
  ${EndIf}
FunctionEnd

; Input: path.
; Output: content (SetErrors and "" if the file is missing, unreadable, or
; not valid UTF-8).
; Reads a whole file strictly as UTF-8: a BOM, if present, is skipped;
; invalid byte sequences set the error flag instead of being replaced.
; Mirrors the .NET UTF8Encoding($false, $true) read install.ps1 used before
; rewriting the config file, so a non-UTF-8 file is refused instead of
; silently corrupted.
Function ReadUtf8FileStrict
  Pop $0 ; path

  ClearErrors
  FileOpen $1 $0 r
  IfErrors readutf8_fail_noclose

  System::Call 'kernel32::GetFileSize(i r1, i 0) i .r2'
  ${If} $2 <= 0
    FileClose $1
    Push ""
    Return
  ${EndIf}

  System::Alloc $2
  Pop $3
  ${If} $3 = 0
    FileClose $1
    SetErrors
    Push ""
    Return
  ${EndIf}

  System::Call 'kernel32::ReadFile(i r1, i r3, i r2, *i .r4, i 0) i .r7'
  FileClose $1
  ${If} $7 = 0
    System::Free $3
    SetErrors
    Push ""
    Return
  ${EndIf}

  StrCpy $8 0
  ${If} $4 >= 3
    System::Call '*$3(&i1 .r6, &i1 .r7, &i1 .r5)'
    IntOp $6 $6 & 0xFF
    IntOp $7 $7 & 0xFF
    IntOp $5 $5 & 0xFF
    ${If} $6 = 0xEF
    ${AndIf} $7 = 0xBB
    ${AndIf} $5 = 0xBF
      StrCpy $8 3
    ${EndIf}
  ${EndIf}

  IntOp $4 $4 - $8
  ${If} $4 <= 0
    System::Free $3
    Push ""
    Return
  ${EndIf}
  IntOp $7 $3 + $8

  ; MB_ERR_INVALID_CHARS = 8: refuse a buffer that is not valid UTF-8,
  ; instead of the lossy default decoding that would replace bad bytes.
  System::Call 'kernel32::MultiByteToWideChar(i 65001, i 8, i r7, i r4, i 0, i 0) i .r8'
  ${If} $8 <= 0
    System::Free $3
    SetErrors
    Push ""
    Return
  ${EndIf}

  IntOp $9 $8 + 1
  IntOp $9 $9 * 2
  System::Alloc $9
  Pop $9
  ${If} $9 = 0
    System::Free $3
    SetErrors
    Push ""
    Return
  ${EndIf}

  System::Call 'kernel32::MultiByteToWideChar(i 65001, i 8, i r7, i r4, i r9, i r8) i .r6'
  ${If} $6 <= 0
    System::Free $9
    System::Free $3
    SetErrors
    Push ""
    Return
  ${EndIf}

  System::Call '*$9(&w$8 .r0)'
  System::Free $9
  System::Free $3
  Push $0
  Return

  readutf8_fail_noclose:
  Push ""
FunctionEnd

; No input. Output: a base64 string holding 32 cryptographically random
; bytes (SetErrors and "" on failure). Matches the format
; [Convert]::ToBase64String produced in install.ps1's app key file.
Function GenerateAppKeyBase64
  StrCpy $2 ""

  System::Alloc 32
  Pop $0
  ${If} $0 = 0
    SetErrors
    Push $2
    Return
  ${EndIf}
  ; BCRYPT_USE_SYSTEM_PREFERRED_RNG = 2; hAlgorithm must be NULL with it.
  System::Call 'bcrypt::BCryptGenRandom(i 0, i r0, i 32, i 2) i .r1'
  ${If} $1 <> 0
    System::Free $0
    SetErrors
    Push $2
    Return
  ${EndIf}
  System::Call 'crypt32::CryptBinaryToStringA(i r0, i 32, i ${CRYPT_STRING_BASE64_NOCRLF}, m .r2, *i ${NSIS_MAX_STRLEN} r3) i .r1'
  System::Free $0
  ${If} $1 = 0
    SetErrors
    StrCpy $2 ""
  ${EndIf}
  Push $2
FunctionEnd

; Input: path.
; Applies the SYSTEM + Administrators (full control, inheritance removed)
; ACL install.ps1 used, plus the configured service account ($Account) when
; one is set.
Function SetDirectoryAcl
  Pop $0

  nsExec::ExecToLog '"$WINDIR\sysnative\icacls.exe" "$0" /inheritance:r /grant:r *S-1-5-18:(OI)(CI)F *S-1-5-32-544:(OI)(CI)F'
  Pop $1
  ${If} $1 <> 0
    DetailPrint "icacls failed on $0 (exit $1)"
    SetErrors
  ${EndIf}
  ${If} $Account != ""
    nsExec::ExecToLog '"$WINDIR\sysnative\icacls.exe" "$0" /grant:r "$Account:(OI)(CI)F"'
    Pop $1
    ${If} $1 <> 0
      DetailPrint "icacls grant to $Account failed on $0 (exit $1)"
      SetErrors
    ${EndIf}
  ${EndIf}
FunctionEnd

; Input: path, "1" for Administrators to also get full control (so a
; reinstall can overwrite the file) or "0" for Administrators read-only too.
; Read-only ACL for the config file and app key: SYSTEM always reads, and
; the configured service account ($Account), if any, only reads.
Function SetFileAclReadOnly
  Pop $1 ; adminFull
  Pop $0 ; path

  ${If} $1 == "1"
    StrCpy $2 "F"
  ${Else}
    StrCpy $2 "R"
  ${EndIf}
  nsExec::ExecToLog '"$WINDIR\sysnative\icacls.exe" "$0" /inheritance:r /grant:r *S-1-5-18:R "*S-1-5-32-544:$2"'
  Pop $2
  ${If} $2 <> 0
    DetailPrint "icacls failed on $0 (exit $2)"
    SetErrors
  ${EndIf}
  ${If} $Account != ""
    nsExec::ExecToLog '"$WINDIR\sysnative\icacls.exe" "$0" /grant:r "$Account:R"'
    Pop $2
    ${If} $2 <> 0
      DetailPrint "icacls grant to $Account failed on $0 (exit $2)"
      SetErrors
    ${EndIf}
  ${EndIf}
FunctionEnd

; Input: flag text, e.g. "/NOSTART".
; Output: "1" if present as a whole word in $CmdLinePadded, else "0".
; GetOptions expects a value, so a standalone flag is matched by scanning a
; space-padded copy of the command line instead; matching is exact-case,
; matching how every flag is documented in docs/reference/scripts.md.
Function HasFlag
  Pop $0
  StrLen $1 $CmdLinePadded
  StrLen $2 $0
  IntOp $3 $1 - $2
  StrCpy $4 0
  hasflag_scan:
    ${If} $4 > $3
      StrCpy $5 "0"
      Goto hasflag_done
    ${EndIf}
    StrCpy $6 $CmdLinePadded $2 $4
    ${If} $6 == $0
      ; The flag is a whole word when the characters just before and just
      ; after it are spaces ($CmdLinePadded is padded with one on each side).
      IntOp $7 $4 - 1
      StrCpy $7 $CmdLinePadded 1 $7
      IntOp $8 $4 + $2
      StrCpy $9 $CmdLinePadded 1 $8
      ${If} $7 == " "
      ${AndIf} $9 == " "
        StrCpy $5 "1"
        Goto hasflag_done
      ${EndIf}
    ${EndIf}
    IntOp $4 $4 + 1
    Goto hasflag_scan
  hasflag_done:
  Push $5
FunctionEnd

; Parses every /OPTION this installer accepts from $CmdLineRaw /
; $CmdLinePadded into the Opt* variables.
Function ParseCommandLineOptions
  ${GetParameters} $CmdLineRaw
  StrCpy $CmdLinePadded " $CmdLineRaw "

  ClearErrors
  ${GetOptions} $CmdLineRaw "/CONFIG=" $OptConfig
  IfErrors 0 optconfig_ok
    StrCpy $OptConfig ""
  optconfig_ok:
  ClearErrors
  ${GetOptions} $CmdLineRaw "/ORIGIN=" $OptOrigin
  IfErrors 0 optorigin_ok
    StrCpy $OptOrigin ""
  optorigin_ok:
  ClearErrors
  ${GetOptions} $CmdLineRaw "/BIND=" $OptBind
  IfErrors 0 optbind_ok
    StrCpy $OptBind ""
  optbind_ok:
  ClearErrors
  ${GetOptions} $CmdLineRaw "/PORT=" $OptPort
  IfErrors 0 optport_ok
    StrCpy $OptPort ""
  optport_ok:
  ClearErrors
  ${GetOptions} $CmdLineRaw "/PROXIES=" $OptProxies
  IfErrors 0 optproxies_ok
    StrCpy $OptProxies ""
  optproxies_ok:
  ClearErrors
  ${GetOptions} $CmdLineRaw "/GITHUBURL=" $OptGithubUrl
  IfErrors 0 optgithuburl_ok
    StrCpy $OptGithubUrl ""
  optgithuburl_ok:
  ClearErrors
  ${GetOptions} $CmdLineRaw "/ACCOUNT=" $OptAccount
  IfErrors 0 optaccount_ok
    StrCpy $OptAccount ""
  optaccount_ok:
  ClearErrors
  ${GetOptions} $CmdLineRaw "/PASSWORD=" $OptPassword
  IfErrors 0 optpassword_ok
    StrCpy $OptPassword ""
  optpassword_ok:
  ClearErrors
  ${GetOptions} $CmdLineRaw "/SERVICENAME=" $OptServiceName
  IfErrors 0 optservicename_ok
    StrCpy $OptServiceName ""
  optservicename_ok:

  Push "/BRIDGE"
  Call HasFlag
  Pop $OptBridge
  Push "/NOSTART"
  Call HasFlag
  Pop $OptNoStart
  Push "/ALLOWDOWNGRADE"
  Call HasFlag
  Pop $OptAllowDowngrade
  Push "/REMOVEDATA"
  Call HasFlag
  Pop $OptRemoveData
FunctionEnd

;--------------------------------
; .onInit: detect an existing install, parse the command line, guard against
; downgrades.

Function .onInit
  SetShellVarContext all

  ${IfNot} ${RunningX64}
    !insertmacro TorbitMessage MB_ICONSTOP "Torbit requires 64-bit Windows."
    SetErrorLevel 1
    Quit
  ${EndIf}
  ; Without this, HKLM reads/writes below would silently go through the
  ; WOW6432Node view instead of the real 64-bit registry, since this
  ; installer runs as a 32-bit process.
  SetRegView 64

  StrCpy $ServiceName "${ORBIT_SERVICE_NAME_DEFAULT}"
  StrCpy $DataDir "$APPDATA\Torbit"
  StrCpy $IsUpgrade "0"
  StrCpy $OldVersion ""
  StrCpy $Account ""
  StrCpy $Password ""

  Call ParseCommandLineOptions

  ; An existing torbit install (0.6.0+2 or later) registers itself here.
  ReadRegStr $0 HKLM "${TORBIT_REGKEY}" "InstallDir"
  ${If} $0 != ""
    StrCpy $INSTDIR $0
    ReadRegStr $DataDir HKLM "${TORBIT_REGKEY}" "DataDir"
    ReadRegStr $ServiceName HKLM "${TORBIT_REGKEY}" "ServiceName"
    ReadRegStr $Account HKLM "${TORBIT_REGKEY}" "Account"
    ReadRegStr $OldVersion HKLM "${TORBIT_REGKEY}" "Version"
    StrCpy $IsUpgrade "1"
  ${Else}
    ; install.ps1-era installs (including the pre-rebrand "Worbit" name) never
    ; wrote a registry key; detect them by their default folders instead.
    ${If} ${FileExists} "$PROGRAMFILES64\Torbit\orbit.exe"
      StrCpy $INSTDIR "$PROGRAMFILES64\Torbit"
      StrCpy $DataDir "$APPDATA\Torbit"
      StrCpy $IsUpgrade "1"
    ${ElseIf} ${FileExists} "$PROGRAMFILES64\Worbit\orbit.exe"
      StrCpy $INSTDIR "$PROGRAMFILES64\Worbit"
      StrCpy $DataDir "$APPDATA\Worbit"
      StrCpy $IsUpgrade "1"
    ${EndIf}
  ${EndIf}

  ${If} $IsUpgrade == "0"
    ; Fresh install: keep the legacy Worbit folder names only if they already
    ; exist and Torbit does not, same as install.ps1's defaults.
    ${IfNot} ${FileExists} "$PROGRAMFILES64\Torbit"
    ${AndIf} ${FileExists} "$PROGRAMFILES64\Worbit"
      StrCpy $INSTDIR "$PROGRAMFILES64\Worbit"
    ${EndIf}
    ${IfNot} ${FileExists} "$APPDATA\Torbit"
    ${AndIf} ${FileExists} "$APPDATA\Worbit"
      StrCpy $DataDir "$APPDATA\Worbit"
    ${EndIf}
  ${EndIf}

  ${If} $OptServiceName != ""
    StrCpy $ServiceName $OptServiceName
  ${EndIf}

  ; Downgrade guard: compare "<upstream>+<overlay>" numerically by mapping
  ; the "+" to a dotted version component that WordFunc's VersionCompare
  ; already understands.
  StrCpy $DowngradeAllowed "1"
  ${If} $IsUpgrade == "1"
  ${AndIf} $OldVersion != ""
    Push $OldVersion
    Call ComparableVersion
    Pop $1
    Push "${VERSION}"
    Call ComparableVersion
    Pop $2
    ${VersionCompare} $1 $2 $3
    ${If} $3 == "1"
      ; $OldVersion > ${VERSION}: refuse unless explicitly overridden.
      StrCpy $DowngradeAllowed "0"
      ${If} $OptAllowDowngrade == "1"
        StrCpy $DowngradeAllowed "1"
      ${ElseIf} ${Silent}
        DetailPrint "refusing to downgrade Torbit $OldVersion to ${VERSION} (pass /ALLOWDOWNGRADE to override)"
        SetErrorLevel 1
        Quit
      ${EndIf}
      ; Interactive, not yet allowed: PageUpgradeSummary asks for confirmation.
    ${EndIf}
  ${EndIf}
FunctionEnd

;--------------------------------
; Welcome / upgrade summary

Function PageUpgradeSummaryShow
  ${If} $IsUpgrade != "1"
    Abort
  ${EndIf}
  !insertmacro MUI_HEADER_TEXT "Upgrade Torbit" "An existing install was found."
  nsDialogs::Create 1018
  Pop $Dialog

  ${If} $OldVersion != ""
    ${NSD_CreateLabel} 0 0 100% 36u "Upgrading Torbit $OldVersion to ${VERSION}.$\r$\n$\r$\nThe install directory, data directory, config, app key, service name, and service account are kept as-is."
  ${Else}
    ${NSD_CreateLabel} 0 0 100% 36u "Upgrading an existing install (version unknown; it predates the registry entry this installer writes) to ${VERSION}.$\r$\n$\r$\nThe install directory, data directory, config, app key, and service name are kept as-is."
  ${EndIf}
  Pop $0

  ${NSD_CreateLabel} 0 42u 100% 18u "Install directory: $INSTDIR$\r$\nData directory: $DataDir$\r$\nService name: $ServiceName"
  Pop $0

  ${NSD_CreateLabel} 0 64u 100% 18u "Before replacing orbit.exe, the current binary is kept as orbit.exe.previous. If this upgrade fails, it is restored automatically; see docs/guides/upgrade.md for a manual rollback."
  Pop $0

  StrCpy $hDowngradeCheck ""
  ${If} $DowngradeAllowed == "0"
    ${NSD_CreateCheckbox} 0 92u 100% 12u "I understand this installs an older version than $OldVersion and want to continue"
    Pop $hDowngradeCheck
  ${EndIf}

  nsDialogs::Show
FunctionEnd

Function PageUpgradeSummaryLeave
  ${If} $DowngradeAllowed == "0"
    ${NSD_GetState} $hDowngradeCheck $0
    ${If} $0 <> ${BST_CHECKED}
      !insertmacro TorbitMessage MB_ICONEXCLAMATION "This would downgrade Torbit $OldVersion to ${VERSION}. Check the box to continue, or cancel and install a newer version."
      Abort
    ${EndIf}
    StrCpy $DowngradeAllowed "1"
  ${EndIf}
FunctionEnd

;--------------------------------
; Directory page: fixed on upgrades.

Function PageDirectoryPre
  ${If} $IsUpgrade == "1"
    Abort
  ${EndIf}
FunctionEnd

;--------------------------------
; Config wizard page: skipped when a config already exists (upgrades, or a
; reinstall over a kept config), when /CONFIG points at a file, or in a
; silent install (where /ORIGIN and friends, or /CONFIG, supply values).

Function ComputeConfigPaths
  StrCpy $ConfigPath "$DataDir\config\torbit.env"
  ${If} ${FileExists} $ConfigPath
    StrCpy $ConfigExists "1"
  ${Else}
    StrCpy $ConfigExists "0"
  ${EndIf}
FunctionEnd

Function PageConfigShow
  Call ComputeConfigPaths
  ${If} $ConfigExists == "1"
    Abort
  ${EndIf}
  ${If} $OptConfig != ""
    Abort
  ${EndIf}
  ${If} ${Silent}
    Abort
  ${EndIf}
  !insertmacro MUI_HEADER_TEXT "Configure Torbit" "Set the server's public origin and network."
  nsDialogs::Create 1018
  Pop $Dialog

  ${NSD_CreateLabel} 0 0 100% 10u "Public origin (https://, used in production):"
  Pop $0
  ${NSD_CreateText} 0 11u 100% 12u "$Origin"
  Pop $hOrigin

  ${NSD_CreateLabel} 0 27u 48% 10u "Bind address:"
  Pop $0
  ${NSD_CreateText} 0 38u 48% 12u "$Bind"
  Pop $hBind

  ${NSD_CreateLabel} 52% 27u 48% 10u "Port:"
  Pop $0
  ${NSD_CreateText} 52% 38u 48% 12u "$Port"
  Pop $hPort

  ${NSD_CreateLabel} 0 54u 100% 10u "Trusted reverse proxy addresses (never 0.0.0.0/0 or ::/0):"
  Pop $0
  ${NSD_CreateText} 0 65u 100% 12u "$Proxies"
  Pop $hProxies

  ${NSD_CreateLabel} 0 81u 100% 10u "GitHub Enterprise URL (leave blank for github.com):"
  Pop $0
  ${NSD_CreateText} 0 92u 100% 12u "$GithubUrl"
  Pop $hGithubUrl

  ${NSD_CreateCheckbox} 0 110u 100% 12u "Enable the Outlook bridge device registry"
  Pop $hBridge
  ${If} $BridgeEnabled == "1"
    ${NSD_SetState} $hBridge ${BST_CHECKED}
  ${EndIf}

  nsDialogs::Show
FunctionEnd

Function PageConfigLeave
  ${NSD_GetText} $hOrigin $Origin
  ${NSD_GetText} $hBind $Bind
  ${NSD_GetText} $hPort $Port
  ${NSD_GetText} $hProxies $Proxies
  ${NSD_GetText} $hGithubUrl $GithubUrl
  ${NSD_GetState} $hBridge $0
  ${If} $0 = ${BST_CHECKED}
    StrCpy $BridgeEnabled "1"
  ${Else}
    StrCpy $BridgeEnabled "0"
  ${EndIf}

  StrCpy $0 $Origin 8
  ${If} $0 != "https://"
    !insertmacro TorbitMessage MB_ICONEXCLAMATION "ORBIT_PUBLIC_ORIGIN must start with https:// in production."
    Abort
  ${EndIf}
  ${If} $Proxies == "0.0.0.0/0"
  ${OrIf} $Proxies == "::/0"
    !insertmacro TorbitMessage MB_ICONEXCLAMATION "ORBIT_TRUSTED_PROXIES cannot be 0.0.0.0/0 or ::/0."
    Abort
  ${EndIf}
  ${If} $Port == ""
    !insertmacro TorbitMessage MB_ICONEXCLAMATION "ORBIT_PORT is required."
    Abort
  ${EndIf}
FunctionEnd

;--------------------------------
; Service account page: optional, skipped on upgrades (the existing account
; is left alone) and in silent installs (use /ACCOUNT and /PASSWORD).

Function PageAccountShow
  ${If} $IsUpgrade == "1"
    Abort
  ${EndIf}
  ${If} ${Silent}
    Abort
  ${EndIf}
  !insertmacro MUI_HEADER_TEXT "Service logon account" "Optional. Leave blank to run as Local System."
  nsDialogs::Create 1018
  Pop $Dialog

  ${NSD_CreateLabel} 0 0 100% 10u "Account (DOMAIN\user or .\user):"
  Pop $0
  ${NSD_CreateText} 0 11u 100% 12u "$Account"
  Pop $hAccount

  ${NSD_CreateLabel} 0 27u 100% 10u "Password:"
  Pop $0
  ${NSD_CreatePassword} 0 38u 100% 12u ""
  Pop $hPassword

  nsDialogs::Show
FunctionEnd

Function PageAccountLeave
  ${NSD_GetText} $hAccount $Account
  ${NSD_GetText} $hPassword $Password
FunctionEnd

;--------------------------------
; Service control helpers used only from Section "Install" (installer side).

; Input: service name. Output: "1" if sc.exe reports the service exists.
Function ServiceExists
  Pop $0
  nsExec::ExecToStack '"$WINDIR\sysnative\sc.exe" query "$0"'
  Pop $1 ; exit code
  Pop $2 ; output
  ${If} $1 = 0
    Push "1"
  ${Else}
    Push "0"
  ${EndIf}
FunctionEnd

; Stops and unregisters $ServiceName if it exists, same as install.ps1.
Function StopAndRemoveService
  Push "$ServiceName"
  Call ServiceExists
  Pop $0
  ${If} $0 == "1"
    DetailPrint "Stopping the $ServiceName service"
    nsExec::ExecToLog '"$WINDIR\sysnative\sc.exe" stop "$ServiceName"'
    Pop $0
    !insertmacro TorbitWaitService "$ServiceName" "STOPPED"
    ${If} ${FileExists} "$INSTDIR\orbit.exe"
      nsExec::ExecToLog '"$INSTDIR\orbit.exe" service uninstall --name "$ServiceName"'
      Pop $0
    ${Else}
      nsExec::ExecToLog '"$WINDIR\sysnative\sc.exe" delete "$ServiceName"'
      Pop $0
    ${EndIf}
    !insertmacro TorbitWaitService "$ServiceName" "GONE"
  ${EndIf}
FunctionEnd

; Waits for $INSTDIR\orbit.exe to no longer be in use (the SCM reports a
; service stopped before its process has actually exited), probed by
; renaming the file to itself, which Windows refuses while it is still
; mapped for execution. Gives up after ~30 seconds, matching install.ps1's
; Stop-Service timeout.
Function WaitForOrbitExeUnlocked
  ${IfNot} ${FileExists} "$INSTDIR\orbit.exe"
    Return
  ${EndIf}
  StrCpy $0 0
  waitunlock_retry:
    ClearErrors
    Rename "$INSTDIR\orbit.exe" "$INSTDIR\orbit.exe"
    IfErrors 0 waitunlock_done
    IntOp $0 $0 + 1
    ${If} $0 >= 15
      DetailPrint "warning: $INSTDIR\orbit.exe still appears to be in use"
      Return
    ${EndIf}
    Sleep 2000
    Goto waitunlock_retry
  waitunlock_done:
FunctionEnd

; No input. Runs orbit.exe config check, service install, and (unless
; /NOSTART) start. Output: "0" on success, "1" on failure.
Function InstallAndStartService
  System::Call 'kernel32::SetEnvironmentVariableW(w "ORBIT_ENV_FILE", w "$ConfigPath") i .r0'

  nsExec::ExecToLog '"$INSTDIR\orbit.exe" config check'
  Pop $0
  ${If} $0 <> 0
    DetailPrint "orbit.exe config check failed (exit $0)"
    Push "1"
    Return
  ${EndIf}

  nsExec::ExecToLog '"$INSTDIR\orbit.exe" service install --name "$ServiceName" --env-file "$ConfigPath"'
  Pop $0
  ${If} $0 <> 0
    DetailPrint "orbit service install failed (exit $0)"
    Push "1"
    Return
  ${EndIf}

  ${If} $OptNoStart != "1"
    nsExec::ExecToLog '"$WINDIR\sysnative\sc.exe" start "$ServiceName"'
    Pop $0
    ${If} $0 <> 0
      DetailPrint "starting $ServiceName failed (exit $0)"
      ${If} ${FileExists} "$DataDir\logs\orbit.log"
        DetailPrint "last lines of $DataDir\logs\orbit.log:"
        Push "$DataDir\logs\orbit.log"
        Call PrintLogTail
      ${EndIf}
      Push "1"
      Return
    ${EndIf}
  ${EndIf}

  Push "0"
FunctionEnd

; Input: path. Prints up to the file's last ~200 lines to the installer's
; detail log (sc.exe start returns before the service necessarily finishes
; writing its first log lines, so this is best-effort).
Function PrintLogTail
  Pop $0
  FileOpen $1 $0 r
  IfErrors printlog_done
  StrCpy $2 0
  printlog_loop:
    ClearErrors
    FileRead $1 $3
    IfErrors printlog_close
    DetailPrint $3
    IntOp $2 $2 + 1
    ${If} $2 >= 200
      Goto printlog_close
    ${EndIf}
    Goto printlog_loop
  printlog_close:
  FileClose $1
  printlog_done:
FunctionEnd

; No input. Sets the $ServiceName service's logon account to $Account /
; $Password via Win32 ChangeServiceConfigW, so the password never appears on
; a command line (sc.exe config ... password= would put it on argv).
; Output: the Win32 error code (0 on success).
Function SetServiceAccount
  System::Call 'advapi32::OpenSCManagerW(w 0, w 0, i 0xF003F) i .r0'
  ${If} $0 = 0
    System::Call 'kernel32::GetLastError() i .r1'
    Push $1
    Return
  ${EndIf}
  System::Call 'advapi32::OpenServiceW(i r0, w "$ServiceName", i 0xF01FF) i .r2'
  ${If} $2 = 0
    System::Call 'kernel32::GetLastError() i .r1'
    System::Call 'advapi32::CloseServiceHandle(i r0)'
    Push $1
    Return
  ${EndIf}
  ; SERVICE_NO_CHANGE = 0xFFFFFFFF for every parameter left untouched.
  System::Call 'advapi32::ChangeServiceConfigW(i r2, i 0xFFFFFFFF, i 0xFFFFFFFF, i 0xFFFFFFFF, w 0, w 0, i 0, w 0, w "$Account", w "$Password", w 0) i .r3'
  ${If} $3 <> 0
    StrCpy $1 "0"
  ${Else}
    System::Call 'kernel32::GetLastError() i .r1'
  ${EndIf}
  System::Call 'advapi32::CloseServiceHandle(i r2)'
  System::Call 'advapi32::CloseServiceHandle(i r0)'
  Push $1
FunctionEnd

;--------------------------------
; Install

Section "Install" SecInstall
  SetShellVarContext all
  SetRegView 64

  ; Command-line /OPTIONs win over wizard answers (both interactive and
  ; silent installs go through this section).
  ${If} $OptOrigin != ""
    StrCpy $Origin $OptOrigin
  ${EndIf}
  ${If} $OptBind != ""
    StrCpy $Bind $OptBind
  ${EndIf}
  ${If} $OptPort != ""
    StrCpy $Port $OptPort
  ${EndIf}
  ${If} $OptProxies != ""
    StrCpy $Proxies $OptProxies
  ${EndIf}
  ${If} $OptGithubUrl != ""
    StrCpy $GithubUrl $OptGithubUrl
  ${EndIf}
  ${If} $OptBridge == "1"
    StrCpy $BridgeEnabled "1"
  ${EndIf}
  ${If} $OptAccount != ""
    StrCpy $Account $OptAccount
    StrCpy $Password $OptPassword
  ${EndIf}
  ${If} $Bind == ""
    StrCpy $Bind "127.0.0.1"
  ${EndIf}
  ${If} $Port == ""
    StrCpy $Port "8080"
  ${EndIf}
  ${If} $Proxies == ""
    StrCpy $Proxies "127.0.0.1/32"
  ${EndIf}

  SetOutPath "$INSTDIR"
  CreateDirectory "$DataDir"
  CreateDirectory "$DataDir\data"
  CreateDirectory "$DataDir\backups"
  CreateDirectory "$DataDir\logs"
  CreateDirectory "$DataDir\config"

  Push "$INSTDIR"
  Call SetDirectoryAcl
  Push "$DataDir"
  Call SetDirectoryAcl

  Call ComputeConfigPaths
  ; Pre-rebrand installs: keep the configuration under its new name.
  ${If} $ConfigExists == "0"
  ${AndIf} ${FileExists} "$DataDir\config\worbit.env"
    Rename "$DataDir\config\worbit.env" "$ConfigPath"
    StrCpy $ConfigExists "1"
  ${EndIf}

  ${If} $OptConfig != ""
    ${If} $OptConfig != $ConfigPath
      CopyFiles /SILENT "$OptConfig" "$ConfigPath"
    ${EndIf}
    StrCpy $ConfigExists "1"
  ${ElseIf} $ConfigExists == "0"
    ; Fresh install, no existing or supplied config: render the template
    ; with the wizard/silent answers.
    StrCpy $0 "ORBIT_ENV=production$\r$\nORBIT_BIND=$Bind$\r$\nORBIT_PORT=$Port$\r$\nORBIT_PUBLIC_ORIGIN=$Origin$\r$\nORBIT_TRUSTED_PROXIES=$Proxies$\r$\n"
    ${If} $GithubUrl != ""
      StrCpy $0 "$0ORBIT_GITHUB_URL=$GithubUrl$\r$\n"
    ${EndIf}
    StrCpy $0 "$0ORBIT_DATABASE_PATH=$DataDir\data\orbit.sqlite$\r$\nORBIT_ATTACHMENTS_PATH=$DataDir\data\attachments$\r$\nORBIT_BACKUPS_PATH=$DataDir\backups$\r$\nORBIT_LOG_FILE=$DataDir\logs\orbit.log$\r$\nORBIT_APP_KEY_FILE=$DataDir\config\app.key$\r$\n"
    ${If} $BridgeEnabled == "1"
      StrCpy $0 "$0ORBIT_MAIL_BRIDGE_REGISTRY_PATH=$DataDir\config\bridge-registry.json$\r$\n"
    ${EndIf}
    Push $0
    Push "$ConfigPath"
    Call WriteUtf8NoBom
    IfErrors 0 config_write_ok
      DetailPrint "warning: could not write $ConfigPath"
    config_write_ok:
    StrCpy $ConfigExists "1"
  ${EndIf}

  ${If} $ConfigExists == "0"
    DetailPrint "No configuration found at $ConfigPath"
    !insertmacro TorbitMessage MB_ICONSTOP "No configuration was found or provided. Pass /CONFIG=<path to an existing torbit.env>, or rerun the installer interactively."
    SetErrorLevel 1
    Abort
  ${EndIf}

  ; orbit.exe refuses to start without an app key: generate one the first
  ; time, same as install.ps1 did.
  Push "$ConfigPath"
  Push "ORBIT_APP_KEY_FILE"
  Call GetEnvFileValue
  Pop $AppKeyPath
  ClearErrors
  Push "$ConfigPath"
  Push "ORBIT_APP_KEY"
  Call GetEnvFileValue
  Pop $1
  ClearErrors
  StrCpy $AppKeyGenerated "0"
  ${If} $1 == ""
    ${If} $AppKeyPath == ""
      StrCpy $AppKeyPath "$DataDir\config\app.key"
    ${EndIf}
    ${IfNot} ${FileExists} $AppKeyPath
      ${GetParent} $AppKeyPath $2
      CreateDirectory $2
      Call GenerateAppKeyBase64
      Pop $3
      ${If} $3 == ""
        !insertmacro TorbitMessage MB_ICONSTOP "Could not generate an app key. Create ORBIT_APP_KEY_FILE by hand (see windows/torbit.env.example) and rerun."
        Abort
      ${EndIf}
      Push $3
      Push "$AppKeyPath"
      Call WriteUtf8NoBom
      Push "$AppKeyPath"
      Push "0"
      Call SetFileAclReadOnly
      StrCpy $AppKeyGenerated "1"
      DetailPrint "Generated app key: $AppKeyPath"

      ; Point the config at the key file when it did not already name one.
      Push "$ConfigPath"
      Push "ORBIT_APP_KEY_FILE"
      Call GetEnvFileValue
      Pop $4
      ClearErrors
      ${If} $4 == ""
        Push "$ConfigPath"
        Call ReadUtf8FileStrict
        Pop $5
        IfErrors 0 appkey_config_readable
          !insertmacro TorbitMessage MB_ICONSTOP "$ConfigPath is not valid UTF-8; save it as UTF-8 and rerun."
          Abort
        appkey_config_readable:
        StrCpy $6 $5 1 -1
        ${If} $6 != "$\n"
        ${AndIf} $6 != "$\r"
          StrCpy $5 "$5$\r$\n"
        ${EndIf}
        StrCpy $5 "$5ORBIT_APP_KEY_FILE=$AppKeyPath$\r$\n"
        Push $5
        Push "$ConfigPath"
        Call WriteUtf8NoBom
        DetailPrint "Added ORBIT_APP_KEY_FILE=$AppKeyPath to $ConfigPath"
      ${EndIf}
    ${EndIf}
  ${EndIf}
  Push "$ConfigPath"
  Push "1"
  Call SetFileAclReadOnly

  ; Optional bridge device registry directory ACL.
  Push "$ConfigPath"
  Push "ORBIT_MAIL_BRIDGE_REGISTRY_PATH"
  Call GetEnvFileValue
  Pop $0
  IfErrors bridge_registry_done
    ${GetParent} $0 $1
    CreateDirectory $1
    Push $1
    Call SetDirectoryAcl
    DetailPrint "Bridge registry: $0"
  bridge_registry_done:

  ; Keep a copy of the previous binary for upgrade rollback, then stop and
  ; replace the service.
  StrCpy $PreviousExeExisted "0"
  ${If} ${FileExists} "$INSTDIR\orbit.exe"
    StrCpy $PreviousExeExisted "1"
    CopyFiles /SILENT "$INSTDIR\orbit.exe" "$INSTDIR\orbit.exe.previous"
  ${EndIf}

  Call StopAndRemoveService
  Call WaitForOrbitExeUnlocked
  File "/oname=orbit.exe" "${ORBIT_EXE}"

  Call InstallAndStartService
  Pop $0
  ${If} $0 <> 0
    DetailPrint "Install failed; rolling back orbit.exe"
    ${If} $PreviousExeExisted == "1"
      CopyFiles /SILENT "$INSTDIR\orbit.exe.previous" "$INSTDIR\orbit.exe"
      nsExec::ExecToLog '"$INSTDIR\orbit.exe" service install --name "$ServiceName" --env-file "$ConfigPath"'
      Pop $1
      ${If} $OptNoStart != "1"
        nsExec::ExecToLog '"$WINDIR\sysnative\sc.exe" start "$ServiceName"'
        Pop $1
      ${EndIf}
    ${EndIf}
    !insertmacro TorbitMessage MB_ICONSTOP "Installing the $ServiceName service failed; see the log above. The previous binary was restored."
    SetErrorLevel 1
    Abort
  ${EndIf}

  ; Service account: set only when one was given; an upgrade with no
  ; -Account/-Password keeps whatever account the service already has.
  ${If} $Account != ""
    Call SetServiceAccount
    Pop $0
    ${If} $0 <> 0
      !insertmacro TorbitMessage MB_ICONEXCLAMATION "Setting the service logon account for $ServiceName failed (code $0). The service is installed but may need its logon account set by hand in services.msc."
    ${EndIf}
  ${EndIf}

  WriteRegStr HKLM "${TORBIT_REGKEY}" "InstallDir" "$INSTDIR"
  WriteRegStr HKLM "${TORBIT_REGKEY}" "DataDir" "$DataDir"
  WriteRegStr HKLM "${TORBIT_REGKEY}" "ServiceName" "$ServiceName"
  WriteRegStr HKLM "${TORBIT_REGKEY}" "Account" "$Account"
  WriteRegStr HKLM "${TORBIT_REGKEY}" "Version" "${VERSION}"

  WriteUninstaller "$INSTDIR\uninstall.exe"
  WriteRegStr HKLM "${UNINSTALL_REGKEY}" "DisplayName" "Torbit"
  WriteRegStr HKLM "${UNINSTALL_REGKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${UNINSTALL_REGKEY}" "Publisher" "torbit"
  WriteRegStr HKLM "${UNINSTALL_REGKEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKLM "${UNINSTALL_REGKEY}" "DisplayIcon" "$INSTDIR\orbit.exe"
  WriteRegStr HKLM "${UNINSTALL_REGKEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKLM "${UNINSTALL_REGKEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKLM "${UNINSTALL_REGKEY}" "NoModify" 1
  WriteRegDWORD HKLM "${UNINSTALL_REGKEY}" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  WriteRegDWORD HKLM "${UNINSTALL_REGKEY}" "EstimatedSize" "$0"

  DetailPrint ""
  DetailPrint "Installed $ServiceName"
  DetailPrint "  binary: $INSTDIR\orbit.exe"
  DetailPrint "  config: $ConfigPath"
  DetailPrint "  data:   $DataDir"
  DetailPrint "  logs:   $DataDir\logs\orbit.log"
  ${If} $AppKeyGenerated == "1"
    DetailPrint "  key:    $AppKeyPath"
    DetailPrint "  Back up the app key now: without it, saved secrets cannot be decrypted."
  ${EndIf}
SectionEnd

;--------------------------------
; Uninstaller
;
; Everything below is reachable only from the uninstaller (see the file
; header comment). It inlines its small amount of logic - a /REMOVEDATA
; check and the stop/remove-service sequence - instead of calling the
; installer-side Functions above, which the compiled uninstaller cannot see.

Function un.onInit
  SetShellVarContext all
  SetRegView 64
  ${GetParameters} $CmdLineRaw
  StrCpy $0 " $CmdLineRaw "
  StrCpy $OptRemoveData "0"
  StrLen $1 $0
  StrLen $2 "/REMOVEDATA"
  IntOp $3 $1 - $2
  StrCpy $4 0
  un_removedata_scan:
    ${If} $4 > $3
      Goto un_removedata_done
    ${EndIf}
    StrCpy $5 $0 $2 $4
    ${If} $5 == "/REMOVEDATA"
      ; Whole word: the characters just before and just after must be spaces.
      IntOp $6 $4 - 1
      StrCpy $6 $0 1 $6
      IntOp $7 $4 + $2
      StrCpy $8 $0 1 $7
      ${If} $6 == " "
      ${AndIf} $8 == " "
        StrCpy $OptRemoveData "1"
        Goto un_removedata_done
      ${EndIf}
    ${EndIf}
    IntOp $4 $4 + 1
    Goto un_removedata_scan
  un_removedata_done:

  ReadRegStr $DataDir HKLM "${TORBIT_REGKEY}" "DataDir"
  ReadRegStr $ServiceName HKLM "${TORBIT_REGKEY}" "ServiceName"
  ${If} $ServiceName == ""
    StrCpy $ServiceName "${ORBIT_SERVICE_NAME_DEFAULT}"
  ${EndIf}
  ${If} $DataDir == ""
    StrCpy $DataDir "$APPDATA\Torbit"
  ${EndIf}
FunctionEnd

Function un.PageConfirmShow
  !insertmacro MUI_HEADER_TEXT "Uninstall Torbit" "Stop and remove the $ServiceName service."
  nsDialogs::Create 1018
  Pop $Dialog

  ${NSD_CreateLabel} 0 0 100% 20u "This removes $INSTDIR and the $ServiceName service. $DataDir (database, backups, config, app key) is kept unless you check the box below."
  Pop $0

  ${NSD_CreateCheckbox} 0 24u 100% 12u "Remove data too (database, backups, config, app key)"
  Pop $hRemoveDataCheck
  ${If} $OptRemoveData == "1"
    ${NSD_SetState} $hRemoveDataCheck ${BST_CHECKED}
  ${EndIf}

  nsDialogs::Show
FunctionEnd

Function un.PageConfirmLeave
  ${NSD_GetState} $hRemoveDataCheck $0
  ${If} $0 = ${BST_CHECKED}
    StrCpy $OptRemoveData "1"
  ${Else}
    StrCpy $OptRemoveData "0"
  ${EndIf}
FunctionEnd

Section "Uninstall"
  nsExec::ExecToStack '"$WINDIR\sysnative\sc.exe" query "$ServiceName"'
  Pop $0 ; exit code
  Pop $1 ; output
  ${If} $0 = 0
    DetailPrint "Stopping the $ServiceName service"
    nsExec::ExecToLog '"$WINDIR\sysnative\sc.exe" stop "$ServiceName"'
    Pop $0
    !insertmacro TorbitWaitService "$ServiceName" "STOPPED"
    ${If} ${FileExists} "$INSTDIR\orbit.exe"
      nsExec::ExecToLog '"$INSTDIR\orbit.exe" service uninstall --name "$ServiceName"'
      Pop $0
    ${Else}
      nsExec::ExecToLog '"$WINDIR\sysnative\sc.exe" delete "$ServiceName"'
      Pop $0
    ${EndIf}
    !insertmacro TorbitWaitService "$ServiceName" "GONE"
  ${EndIf}

  RMDir /r "$INSTDIR"

  ; Record what the uninstaller decided; a silent run has no other trace.
  FileOpen $9 "$TEMP\torbit-setup.log" a
  FileSeek $9 0 END
  FileWrite $9 "Uninstall: INSTDIR=$INSTDIR DataDir=$DataDir RemoveData=$OptRemoveData args=[$CmdLineRaw]$\r$\n"
  FileClose $9

  ${If} $OptRemoveData == "1"
    ClearErrors
    RMDir /r "$DataDir"
    ${If} ${Errors}
      !insertmacro TorbitMessage MB_ICONEXCLAMATION "Could not remove all of $DataDir; delete what is left by hand."
    ${EndIf}
    DetailPrint "Removed $DataDir"
  ${Else}
    DetailPrint "Kept $DataDir (database, attachments, backups, config, logs)"
  ${EndIf}

  DeleteRegKey HKLM "${UNINSTALL_REGKEY}"
  DeleteRegKey HKLM "${TORBIT_REGKEY}"
SectionEnd
