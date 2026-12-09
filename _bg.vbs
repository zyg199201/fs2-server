Set sh = CreateObject("WScript.Shell")
sh.CurrentDirectory = "E:\封神2\fs2_server"
sh.Environment("PROCESS")("FS2_FIGHT_TRACE") = "1"
sh.Run "cmd /c fs2server.exe >> server_out.log 2>&1", 0, False
