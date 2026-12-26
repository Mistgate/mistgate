# each row: name | go package or "web" | file | old | new | tests to run
import subprocess, sys, pathlib
F="internal/panel/fleet/"; S="internal/panel/store/"; H="internal/panel/health/"; W="web/src/"
B=[
("the stored failure is ignored","fleet",F+"admin_node.go","in.Failed && !told[id]","false && in.Failed && !told[id]"),
("a stored failure of a running one counts","fleet",F+"admin_node.go","in.Failed && !told[id]","in.Failed"),
("failed in the statistics counts twice","fleet",F+"admin_node.go",'told[h.InboundID] = h.RunState == "failed" || h.RunState == "active"','told[h.InboundID] = h.RunState == "active"'),
("one that is not failed counts","fleet",F+"admin_node.go","in.Failed && !told[id]","!told[id]"),
("the reason is lost","fleet",F+"admin_node.go","Detail: in.Error}","Detail: \"\"}"),
("the list does not read the state","fleet",S+"fleet_enabled.go","i.state = 'failed', i.last_error","0, i.last_error"),
("the node page does not read the state","fleet",F+"admin_node.go",'Failed: in.State == "failed"','Failed: false'),
("switched off counts in the list","fleet",S+"fleet_enabled.go"," WHERE i.enabled = 1",""),
("random order","fleet",F+"admin_node.go","slices.Sorted(maps.Keys(enabled))","slices.SortedFunc(maps.Keys(enabled), func(a, b string) int { return cmp.Compare(b, a) })"),
("one on its way is no failure","fleet",F+"admin_node.go",'told[h.InboundID] = h.RunState == "failed" || h.RunState == "active"','told[h.InboundID] = true'),
("the handshake by the offset of the Hello","agent","internal/node/agent/l3.go","a.panelTime(time.Unix(r.NewestHandshakeUnix, 0)).Unix()","time.Unix(r.NewestHandshakeUnix, 0).Add(time.Duration(a.offset.Load()) * time.Second).Unix()"),
("the handshake as the kernel says it","agent","internal/node/agent/l3.go","a.panelTime(time.Unix(r.NewestHandshakeUnix, 0)).Unix()","r.NewestHandshakeUnix"),
("before the first statistics","fleet",F+"admin_node.go","view.IntervalEndUnix > 0 && len(","len("),
("a cut list","fleet",F+"admin_node.go"," && len(view.Health) < maxLiveHealth",""),
("codes instead of words","web","web/src/lib/node-status.ts",', "old", "share", "shadowed", "warp"]',"]"),
("the banner counts for itself","web","web/src/screens/node/banner.tsx","Number(params.failed) || failed.length","failed.length"),
("the banner does not name the profile","web","web/src/screens/node/banner.tsx","{count > 1 && profile ?","{false && profile ?"),
]
def run(g):
    if g=="web": c="cd web && pnpm exec vitest run"
    else: c="go test -count=1 -timeout 15m ./internal/%s/"%{"agent":"node/agent"}.get(g,"panel/"+g)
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
