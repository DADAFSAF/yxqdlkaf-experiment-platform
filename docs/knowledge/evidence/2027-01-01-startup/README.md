# CASE-INFRA-0226 实验平台发布后就绪检查连续返回 503（部署运行 4799ac0f56cb2a58667ac17184fb38b0）

[完整回传](linux.txt) SHA256 16f48b2af60a2d1998d55210cd73e700015eb17b556bce88b907d7d6ec522c78

2027-01-01 本机 Windows、WSL Ubuntu、临时 PostgreSQL 18。时区未采集，换行统一为 LF。仓库根目录 PowerShell 实际执行。

```powershell
go test ./config ./cmd/platform -run 'Test(ApplicationSettings|DeploymentMissingSetting|DeploymentProbe|RestoreScenarioSettings)' -count=1
```

```text
ok  	github.com/DADAFSAF/yxqdlkaf-experiment-platform/config	8.294s
ok  	github.com/DADAFSAF/yxqdlkaf-experiment-platform/cmd/platform	8.841s
```

两条路径都用有效计划提交，重启服务处理器后更换幂等键再提交，比较新旧编号并读取任务与报告。暂停后第三个键必须得到 503 和 run_intake_paused。损坏状态与丢失状态均不允许就绪。测试使用交付 SQL 的展开内容和 HTTP 替身，未执行系统服务重启或 Infra 发布。

以下命令仅限隔离单用户测试机，临时库仅监听回环并使用 trust，禁止在共享或生产机器执行。

```powershell
@'
import tempfile,subprocess as sp,os,socket,pathlib
def call(*a,**kw):sp.run(a,check=True,**kw)
with tempfile.TemporaryDirectory(prefix='exp-intake-') as temp:
 p=pathlib.Path(temp)
 env=dict(os.environ,GOOS='linux',GOARCH='amd64',CGO_ENABLED='0')
 call('go','test','-c','-o',str(p/'platform.test'),'./cmd/platform',env=env)
 call('go','test','-c','-o',str(p/'instance.test'),'./internal/instance',env=env)
 path=sp.check_output(['wsl','-d','Ubuntu','-e','wslpath','-u',temp.replace(chr(92),'/')],text=True).strip()
 call('wsl','-d','Ubuntu','-e',path+'/instance.test','-test.run','^TestFirstStartCannotOverridePause$','-test.v')
 with socket.socket() as sock:
  sock.bind(('127.0.0.1',0))
  port=str(sock.getsockname()[1])
 data=str(p/'db')
 call('initdb','-D',data,'-A','trust','-U','fixture','--no-locale','-E','UTF8',stdout=sp.DEVNULL)
 try:
  call('pg_ctl','-D',data,'-l',str(p/'pg.log'),'-o','-h 127.0.0.1 -p '+port,'-w','start')
  call('wsl','-d','Ubuntu','-e','env','PG_V3_TEST_DATABASE_URL=postgres://fixture@127.0.0.1:'+port+'/postgres?sslmode=disable',path+'/platform.test','-test.run','^Test(FirstDeployment|DeploymentProbe)$','-test.v','-test.timeout=100s',cwd='cmd/platform')
 finally:
  if (p/'db/postmaster.pid').exists():call('pg_ctl','-D',data,'-m','fast','-w','stop')
print('temporary directory removed:',not p.exists())
'@ | python3.13 -B -
```
