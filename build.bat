@echo off
go build -trimpath -ldflags "-H windowsgui -s -w" -o Symput.exe .
pause
