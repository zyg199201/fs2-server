@echo off
rem 后台启动 fs2_server（由计划任务调用；进程本身作为任务主体常驻）
cd /d E:\封神2\fs2_server
fs2server.exe >> server_out.log 2>&1
