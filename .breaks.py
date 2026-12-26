# each row: name | go package or "web" | file | old | new | tests to run
import subprocess, sys, pathlib
F="internal/panel/fleet/"; S="internal/panel/store/"; H="internal/panel/health/"; W="web/src/"
B=[
("down ignores Up","health",S+"node_live.go","return f.Up == 0 && now","return now"),
("no hold inside the minute","health",H+"eval.go","d.holdKeys[k] = true\n\t\t\t} else if t.in.Enabled","\n\t\t\t} else if t.in.Enabled"),
("no hold after a reconnect","health",H+"eval.go","|| unheard { // it may","|| unheard && false { // it may"),
("a switched off inbound alerts","health",H+"eval.go","} else if t.in.Enabled && (t.in.State","} else if (t.in.State"),
("a stopped one is not counted for NO_TRAFFIC","health",H+"eval.go",'if s.skipReason(t, live[t.node.ID]) != "" {','if stopped || s.skipReason(t, live[t.node.ID]) != "" {'),
("the checks speak over the stop","health",H+"eval.go","if quiet[f.t.in.ID] {","if false && quiet[f.t.in.ID] {"),
("live reason is lost","health",H+"eval.go",'c.params["error_detail"] = f.Detail',"_ = f.Detail"),
("a clean port check excuses","health",H+"eval.go","noTraffic = !slices.ContainsFunc(nodeJudgedFailing, func(p probed) bool { return !down[p.t.in.ID] })","noTraffic = false"),
("no minute for no traffic","health",H+"eval.go","stopped || unheard, stopped && f.Down(now)","stopped || unheard, stopped"),
("one down is enough","health",H+"eval.go","noTraffic = !slices.ContainsFunc(nodeJudgedFailing, func(p probed) bool { return !down[p.t.in.ID] })","noTraffic = slices.ContainsFunc(nodeJudgedFailing, func(p probed) bool { return down[p.t.in.ID] })"),
("no hold of no traffic","health",H+"eval.go","if !noTraffic && !slices.ContainsFunc(nodeJudgedFailing, func(p probed) bool { return !quiet[p.t.in.ID] }) {","if false {"),
("a check from before the start counts","health",H+"eval.go","startedSince[t.in.ID] = f.Up > c.last.At.Unix()","startedSince[t.in.ID] = false"),
("an old failure holds against a pass","health",H+"eval.go","\t\t\tif noTraffic && slices.ContainsFunc(nodeJudgedFailing, func(p probed) bool { return startedSince","\t\t\tif slices.ContainsFunc(nodeJudgedFailing, func(p probed) bool { return startedSince"),
("an old failure is not held","health",H+"eval.go","its next check decides\n\t\t\t\td.holdKeys[key{kNoTraffic, n.ID, \"\"}] = true","its next check decides"),
("the list is never parsed","store",S+"node_live.go","instr(l.live_json, '\"failing\":') > 0","instr(l.live_json, '\"failing\":') > 9999999"),
]
def run(g):
    if g=="web": c="cd web && pnpm exec vitest run"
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
