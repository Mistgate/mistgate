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
("down ignores Up","health",S+"node_live.go","return f.Up == 0 && now","return now"),
("no hold inside the minute","health",H+"eval.go","d.holdKeys[k] = true\n\t\t\t} else if t.in.Enabled","\n\t\t\t} else if t.in.Enabled"),
("no hold after a reconnect","health",H+"eval.go","|| unheard { // it may","|| unheard && false { // it may"),
("a switched off inbound alerts","health",H+"eval.go","} else if t.in.Enabled && (t.in.State","} else if (t.in.State"),
("a stopped one is not counted for NO_TRAFFIC","health",H+"eval.go",'if s.skipReason(t, live[t.node.ID]) != "" {','if stopped || s.skipReason(t, live[t.node.ID]) != "" {'),
("the checks speak over the stop","health",H+"eval.go","if quiet[f.t.in.ID] {","if false && quiet[f.t.in.ID] {"),
("live reason is lost","health",H+"eval.go",'c.params["error_detail"] = f.Detail',"_ = f.Detail"),
("a clean port check excuses","health",H+"eval.go","return !quiet[p.t.in.ID] && panelUDPPath","return panelUDPPath"),
("the list is never parsed","store",S+"node_live.go","instr(l.live_json, '\"failing\":') > 0","instr(l.live_json, '\"failing\":') > 9999999"),
]
def run(g):
    if g=="web": c="cd web && pnpm exec vitest run src/lib/inbound-error.test.ts src/lib/node-status.test.ts src/screens/node/profiles.test.tsx src/screens/node/profiles-tab.test.tsx"
    else: c="go test -count=1 -timeout 15m ./internal/panel/%s/"%g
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
