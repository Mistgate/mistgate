# each row: name | go package or "web" | file | old | new | tests to run
import subprocess, sys, pathlib
F="internal/panel/fleet/"; S="internal/panel/store/"; H="internal/panel/health/"; W="web/src/"
N="internal/node/"
B=[
("the offset is added again","agent",N+"agent/agent.go","return now.Add(time.Duration(a.offsetNow())*time.Second - now.Sub(t))","return now.Add(2*time.Duration(a.offsetNow())*time.Second - now.Sub(t))"),
("the offset of the Hello only","agent",N+"agent/agent.go","time.Duration(a.offsetNow())*time.Second - now.Sub(t)","time.Duration(a.offset.Load())*time.Second - now.Sub(t)"),
("no offset","agent",N+"agent/stats.go","a.panelTime(h.Since).Unix()","h.Since.Unix()"),
("no offset of a session","agent",N+"agent/stats.go","a.panelTime(s.Since).Unix()","s.Since.Unix()"),
("awg by the panel's clock","awg",N+"awg/engine.go","now: time.Now, backend","now: env.Now, backend"),
("hysteria2 state","hysteria2",N+"hysteria2/hysteria2.go","in.state, in.detail, in.since = s, detail, time.Now()","in.state, in.detail, in.since = s, detail, in.e.now()"),
("hysteria2 session","hysteria2",N+"hysteria2/index.go","s := &session{cs: cs, asn: asn, since: time.Now(), startBytes","s := &session{cs: cs, asn: asn, since: in.e.now(), startBytes"),
("hysteria2 session of a connection","hysteria2",N+"hysteria2/index.go","since: time.Now(), conn: conn","since: in.e.now(), conn: conn"),
("vless state","vless",N+"vless/vless.go",'in.everServe = plugin.RunRunning, "", time.Now(), true','in.everServe = plugin.RunRunning, "", in.e.now(), true'),
("vless session","vless",N+"vless/egress.go","cs.since = time.Now()","cs.since = cs.now()"),
("trusttunnel state","trusttunnel",N+"trusttunnel/engine.go",'in.everServe = plugin.RunRunning, "", time.Now(), true','in.everServe = plugin.RunRunning, "", in.e.now(), true'),
("trusttunnel session","trusttunnel",N+"trusttunnel/tunnel.go","cs.connections[connection] = time.Now()","cs.connections[connection] = in.e.now()"),
("mist state","mist",N+"mist/engine.go","since: time.Now(), restarts","since: e.env.Now(), restarts"),
("mist session","mist",N+"mist/stats.go","since = time.Now()","since = e.env.Now()"),
("mtproto state","mtproto",N+"mtproto/engine.go","in.state, in.detail, in.since = state, detail, time.Now()","in.state, in.detail, in.since = state, detail, in.e.now()"),
("mtproto session","mtproto","internal/mtproto/mtproto.go","SNI: normalizeDomain(hello.sni), Since: time.Now(),","SNI: normalizeDomain(hello.sni), Since: now,"),
("dnstunnel state","dnstunnel",N+"dnstunnel/inbound.go","in.state, in.detail, in.since = state, detail, time.Now()","in.state, in.detail, in.since = state, detail, in.e.now()"),
]
def run(g):
    if g=="web": c="cd web && pnpm exec vitest run"
    else: c="go test -count=1 -timeout 15m %s ./internal/%s/"%("-run 'TestTimes|TestClockSkew|TestOffset'" if g=="agent" else "", "panel/fleet" if g=="fleet" else "node/"+g)
    r=subprocess.run(["bash","-c",c],capture_output=True,text=True); return r.returncode,r.stdout+r.stderr
g=sys.argv[1]; part,of=map(int,sys.argv[2].split("/")); bad=0
rows=[b for b in B if b[1]==g][part::of]
rc,out=run(g); print("BASE",g,"ok" if rc==0 else "FAIL\n"+out[-3000:],flush=True); bad+=rc!=0
for n,_,f,o,w in rows:
    p=pathlib.Path(f); src=p.read_text()
    if src.count(o)!=1: print("NOPATCH",n,src.count(o),flush=True); bad+=1; continue
    p.write_text(src.replace(o,w)); rc,out=run(g); p.write_text(src)
    hits=[l.strip() for l in out.splitlines() if l.startswith("--- FAIL") or l.strip().startswith("FAIL ") or "declared and not used" in l or "build failed" in l]
    comp="build failed" in out
    print("BUILD" if comp else "CAUGHT" if rc else "MISSED",n,"|"," ; ".join(hits[:4])[:300],flush=True); bad+=comp or rc==0
sys.exit(bad>0)
