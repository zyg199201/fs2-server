"""为 Go 侧 migrate 测试生成一份最小 SQLite 数据库。

用法: python test/gen_migrate_testdb.py

输出 test/golden/migrate_test.db（相对本脚本位置，不依赖绝对路径）。
如果 golden/migrate_test.db 丢失或想重建，重跑本脚本即可。
"""
import os
import sqlite3

HERE = os.path.dirname(os.path.abspath(__file__))
path = os.path.join(HERE, "golden", "migrate_test.db")
os.makedirs(os.path.dirname(path), exist_ok=True)
if os.path.exists(path):
    os.remove(path)
c = sqlite3.connect(path)
c.executescript("""
CREATE TABLE accounts (
  ums TEXT PRIMARY KEY, passwd_md5 TEXT NOT NULL, ums_type INTEGER DEFAULT 0,
  licence TEXT, real_name TEXT, idcard TEXT, created_at TEXT, last_login TEXT
);
CREATE TABLE characters (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ums TEXT NOT NULL, name TEXT NOT NULL,
  server_id INTEGER NOT NULL, level INTEGER DEFAULT 1, icon INTEGER DEFAULT 0,
  hp INTEGER DEFAULT 1000, hp_max INTEGER DEFAULT 1000,
  mp INTEGER DEFAULT 500, mp_max INTEGER DEFAULT 500,
  attack INTEGER DEFAULT 12, defence INTEGER DEFAULT 6,
  speed INTEGER DEFAULT 10, mingzhong INTEGER DEFAULT 10,
  exp INTEGER DEFAULT 0, exp_next INTEGER DEFAULT 100,
  jingjie INTEGER DEFAULT 1, school INTEGER DEFAULT 1,
  cash INTEGER DEFAULT 100, yuanbao INTEGER DEFAULT 0,
  faction TEXT DEFAULT '', title TEXT DEFAULT '',
  skills TEXT DEFAULT '', depart INTEGER DEFAULT 11,
  shortcuts TEXT DEFAULT '', pet_icon INTEGER DEFAULT 0,
  pets TEXT DEFAULT '[]', fight_summon_id INTEGER DEFAULT 0,
  created_at TEXT
);
INSERT INTO accounts(ums, passwd_md5, real_name, created_at)
  VALUES('zyg2012','e10adc3949ba59abbe56e057f20f883e','tester','2026-11-30 00:00:00');
INSERT INTO accounts(ums, passwd_md5, real_name, created_at)
  VALUES('player2','xxxxxxxx','tester2','2026-11-30 00:00:00');
INSERT INTO characters(ums,name,server_id,level,school,hp,hp_max,cash,skills,faction,created_at)
  VALUES('zyg2012','主公',104001,50,111,1000,1000,500,'11010,11011','镇国府','2026-11-30 00:00:00');
INSERT INTO characters(ums,name,server_id,level,school,hp,hp_max,cash,skills,faction,created_at)
  VALUES('player2','二号',104001,45,112,900,900,300,'12010','河洛','2026-11-30 00:00:00');
""")
c.commit()
c.close()
print("wrote", path)