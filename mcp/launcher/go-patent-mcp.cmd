@echo off
rem Windows launcher for go-patent-mcp: picks the amd64 dist binary.
set "DIR=%~dp0"
set "BIN=%DIR%..\dist\go-patent-mcp-windows-amd64.exe"
if not exist "%BIN%" (
  echo go-patent-mcp binary missing for windows/amd64; run make binaries in mcp/ 1>&2
  exit /b 1
)
"%BIN%" %*