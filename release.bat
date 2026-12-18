@echo off
rem Usage: release.bat v1.0.1   (pushes your changes and tags the version; GitHub builds the release)
if "%1"=="" (echo Usage: release.bat v1.0.1 & exit /b 1)
git add -A
git commit -m "Release %1"
git tag %1
git push && git push origin %1
