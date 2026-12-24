#!/usr/bin/env python3
"""decktop 真 PTY 冒烟测试: 大窗口启动 → 缩窗口 → 输入交互 → 鼠标切页.

tcell 用绝对定位 + 增量重绘, 因此把输出流灌进一个 80x24 的
grid 重放器就能还原任意时刻的屏幕, 用于检查:
  1. resize 后边框无双线鬼影 ("GPU Charts" 恰好出现一次)
  2. 命令页输入回显与输出正常
  3. 鼠标点击可以切 Tab
"""
import fcntl
import os
import pty
import re
import select
import signal
import struct
import sys
import time
import unicodedata

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = sys.argv[1] if len(sys.argv) > 1 else os.path.join(REPO, "bin", "decktop")

pid, fd = pty.fork()
if pid == 0:
    os.execv(BIN, ["decktop", "-c", os.path.join(REPO, "config.yml"), "sh=sh", "logs=seq 1 50"])

out = bytearray()

def setsz(rows, cols):
    fcntl.ioctl(fd, 0x5414, struct.pack("HHHH", rows, cols, 0, 0))

def slurp(dur):
    end = time.time() + dur
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], 0.2)
        if r:
            try:
                out.extend(os.read(fd, 65536))
            except OSError:
                return

def replay(data: bytes, W=80, H=24):
    """极简 vt 重放器: 绝对定位 + 可打印字符, 返回屏幕快照."""
    grid = [[" "] * W for _ in range(H)]
    x = y = 0
    tok = re.compile(
        r"\x1b\[[0-9;:<=>?]*[a-zA-Z]|\x1b][^\x07\x1b]*(\x07|\x1b\\)|\x1b[\(\)][0-9A-Za-z]?|[\r\n\t]|\x1b")
    s = data.decode("utf-8", "replace")
    i = 0
    while i < len(s):
        m = tok.match(s, i)
        if not m:
            j = s.find("\x1b", i)
            j = len(s) if j < 0 else j
            for c in s[i:j]:
                if 0 <= x < W and 0 <= y < H:
                    grid[y][x] = c  # 空格也要写入: tcell 增量重绘靠空格清格
                x += 2 if unicodedata.east_asian_width(c) in "FW" else 1
                if x >= W:
                    x, y = 0, min(y + 1, H - 1)
            i = j
            continue
        t = m.group(0)
        if t == "\r":
            x = 0
        elif t == "\n":
            y = min(y + 1, H - 1)
        elif t == "\t":
            x = min((x // 8 + 1) * 8, W - 1)
        elif t.startswith("\x1b["):
            nums = re.findall(r"\d+", t)
            fin = t[-1]
            if fin == "H":
                y = (int(nums[0]) - 1 if nums else 1)
                x = (int(nums[1]) - 1 if len(nums) > 1 else 1)
                y = max(0, min(y - 1, H - 1))
                x = max(0, min(x, W - 1))
            elif fin in "JK":
                mode = int(nums[0]) if nums else 0
                if fin == "J" and mode == 2:
                    grid = [[" "] * W for _ in range(H)]
                else:
                    for c in range(x, W):
                        grid[y][c] = " "
        # 其它转义(SGR/OSC/charset)忽略
        i = m.end()
    return "\n".join("".join(r).rstrip() for r in grid)

def mark(label):
    return (label, len(out))

marks = []
setsz(30, 100)
slurp(3)
sh_idx = 5  # sh 命令页的可见位置(gpu,cpu,mem,io,net 固定 5 个内置页)
setsz(24, 80)
slurp(2.5)
marks.append(mark("after-shrink"))
os.write(fd, f"\x02{sh_idx}".encode())  # leader+N → sh 命令页
slurp(0.6)
os.write(fd, b"echo rebuilt-with-tview\r")
slurp(1.2)
marks.append(mark("sh-page"))
# 鼠标点第一个 Tab: 头部 = 概览 1 行 + 每卡一行(头框顶/底边各 1 行),
# 故 Tab 行 SGR = 4 + 卡数; 卡数从 after-shrink 帧的头部卡行(`GPU0: ` 带冒号,
# gpu 页表格行无冒号)数出, 不再硬编码。
frame0 = replay(bytes(out[:marks[0][1]]))
ncards = len(re.findall(r"GPU\d+: ", frame0))
tab_sgr_row = 4 + ncards
os.write(fd, f"\x1b[<0;5;{tab_sgr_row}M\x1b[<0;5;{tab_sgr_row}m".encode())
slurp(0.8)
marks.append(mark("after-click"))
# Tab 循环回绕: 跳末页 logs, 再按 Tab 应回绕到第一个 Tab
os.write(fd, b"\x026\t")
slurp(0.9)
marks.append(mark("tab-wrap"))
os.write(fd, b"\x02q")  # 正常退出
slurp(1.0)
marks.append(mark("quitting"))

exited_cleanly = False
try:
    t0 = time.time()
    while time.time() - t0 < 3:
        p, status = os.waitpid(pid, os.WNOHANG)
        if p:
            exited_cleanly = status == 0
            break
        time.sleep(0.1)
    if not exited_cleanly:
        os.kill(pid, signal.SIGKILL)
except ProcessLookupError:
    exited_cleanly = True

fails = 0
frames = {}
for label, end in marks:
    # tcell 是增量重绘, 所以整段前缀重放 = 该时刻的准确屏幕
    frames[label] = replay(bytes(out[:end]))

# 首屏: 有 nvidia-smi → gpu 页; 无 nvidia-smi → cpu 页(gpu 移到 net 后, 仍可见)
first = " GPU " if " GPU " in frames["after-shrink"] else " CPU "

# 1. 缩窗后: 首页标题恰好一条, 无双线鬼影
f = frames["after-shrink"]
n = f.count(first)
print(f"[after-shrink] {first!r} 出现 {n} 次 (期望 1)")
fails += (n != 1)

# 2. sh 页回显与输出
f2 = frames["sh-page"]
ok = "rebuilt-with-tview" in f2
print(f"[sh-page] 命令回显+输出可见: {ok}")
fails += (not ok)

# 3. 点击第一个 Tab 后回到首页
f3 = frames["after-click"]
ok = first in f3 and "rebuilt-with-tview" not in f3
print(f"[after-click] 已切回第一个 Tab: {ok}")
fails += (not ok)

# 3.5 末尾 Tab 再按 Tab 回绕到首页
f35 = frames["tab-wrap"]
ok = first in f35 and "rebuilt-with-tview" not in f35
print(f"[tab-wrap] Tab 到末尾再按回绕到第一个 Tab: {ok}")
fails += (not ok)

# 4. ^Bq 正常退出
print(f"[quit] ^Bq 正常退出: {exited_cleanly}")
fails += (not exited_cleanly)

print("\n=== after-shrink 帧 ===")
print(frames["after-shrink"])
print("\n=== sh-page 帧 ===")
print(frames["sh-page"])

sys.exit(1 if fails else 0)
