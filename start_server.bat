@echo off
rem Start fs2_server in its own working directory.
rem Working directory matters: players_dir/accounts_dir are relative (players/accounts).
cd /d "E:\封神2\fs2_server"
fs2_server.exe >> server_restart.log 2>&1
