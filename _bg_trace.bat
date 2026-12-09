@echo off
set FS2_FIGHT_TRACE=1
cd /d E:\封神2\fs2_server
start "" /B fs2server.exe >> server_out.log 2>&1
