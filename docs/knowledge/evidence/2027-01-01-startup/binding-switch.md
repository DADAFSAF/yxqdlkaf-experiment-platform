# 站点绑定切换与收单复验

关联 [CASE-INFRA-0226 实验平台发布后就绪检查连续返回 503（部署运行 4799ac0f56cb2a58667ac17184fb38b0）](../../../error-knowledge-base.md#case-infra-0226)。

基于 fcd161dbeda3539d31c435b8f1bac444dca6514a 的未提交工作树。Linux 测试制品 SHA256 见[完整输出](binding-switch.txt)第二行。输出按 LF 保存，SHA256 为 `653533a424d8d1b93e14c22e198226af5edb989c2c8440f28010e376836e1fb4`。两组独立 schema，组内固定数据库和世代。仅重建正式服务处理器，未做 systemd 重启或正式发布。

## 日志解读

- immediate 直接提供执行器。executor-added 从站点 YAML 的只预览绑定开始，环境变量覆盖到 HTTP 替身，撤销覆盖后再恢复。空绑定对象会在预检失败，不能模拟合法的只查询状态。
- 检查 healthz 和 readyz 的 JSON 状态、readyz 的 no-store 与 GET runs。三者均为 200 时仍需看 POST。以同一冻结计划和不同提交键核对，执行开启后两次 202 对应不同 Run，查回报告成功。人工暂停返回 run_intake_paused，撤销覆盖后返回 run_execution_unconfigured，恢复覆盖仍保持暂停。各组最终仅两条 Run。
- 缺文件及目录冒充文件均启动失败，逐字节比较 intake.json 未变。日志中 no fresh installation record 和 malformed intake state 来自错配世代、丢失状态和损坏状态的反例。未模拟实际账号文件权限或生产数据库。

## 复验命令

仅限隔离单用户 Windows 测试机，临时 PostgreSQL 使用回环 trust。仓库根目录执行。

```powershell
@'
import tempfile,subprocess as sp,os,socket,pathlib,hashlib
with tempfile.TemporaryDirectory(prefix='exp-intake-') as temp:
 p=pathlib.Path(temp)
 env=dict(os.environ,GOOS='linux',GOARCH='amd64',CGO_ENABLED='0',GOTMPDIR=temp)
 sp.run(['go','test','-c','-o',str(p/'platform.test'),'./cmd/platform'],env=env,check=True)
 path=sp.check_output(['wsl','-d','Ubuntu','-e','wslpath','-u',p.as_posix()],text=True).strip()
 with socket.socket() as sock:
  sock.bind(('127.0.0.1',0))
  port=str(sock.getsockname()[1])
 data=str(p/'db')
 sp.run(['initdb','-D',data,'-A','trust','-U','fixture','--no-locale','-E','UTF8'],check=True,stdout=sp.DEVNULL)
 try:
  sp.run(['pg_ctl','-D',data,'-l',str(p/'pg.log'),'-o','-h 127.0.0.1 -p '+port,'-w','start'],check=True,stdout=sp.DEVNULL,stderr=sp.DEVNULL)
  print('sha256',hashlib.sha256((p/'platform.test').read_bytes()).hexdigest(),flush=True)
  sp.run(['wsl','-d','Ubuntu','-e','env','PG_V3_TEST_DATABASE_URL=postgres://fixture@127.0.0.1:'+port+'/postgres?sslmode=disable',path+'/platform.test','-test.run','^TestFirstDeployment$','-test.v','-test.timeout=100s'],cwd='cmd/platform',check=True)
 finally:
  if (p/'db/postmaster.pid').exists():sp.run(['pg_ctl','-D',data,'-m','fast','-w','stop'],check=True)
print('temporary directory removed:',not p.exists())
'@ | uv run --no-project python -
```
