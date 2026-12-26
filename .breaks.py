# each row: name | go package or "web" | file | old | new | tests to run
import subprocess, sys, pathlib
F="internal/panel/fleet/"; S="internal/panel/store/"; H="internal/panel/health/"; W="web/src/"
B=[
("heal ignores start time","store",S+"fleet_stats.go","ok && run.StartedAt.Unix() > at {","ok && at > 0 {"),
("heal SQL ignores start time","store",S+"fleet_stats.go","AND inbound.state = 'failed' AND inbound.updated_at < CAST(json_extract(run.value, '$.started_at') AS INTEGER)`","AND inbound.state = 'failed'`"),
("heal a switched off inbound","store",S+"fleet_stats.go",'if enabled != 0 && state == "failed" {','if state == "failed" {'),
("heal keeps the error text","store",S+"fleet_stats.go","SET state = 'active', last_error = '', updated_at","SET state = 'active', updated_at"),
("failing is not read","store",S+"node_live.go","'$.failing'","'$.failling'"),
("minute is five","health",S+"node_live.go","const InboundFailingAfter = time.Minute","const InboundFailingAfter = 5 * time.Minute"),
("down ignores Up","health",S+"node_live.go","return f.Up == 0 && now","return now"),
("no hold inside the minute","health",H+"eval.go","d.holdKeys[k] = true\n\t\t\t\tcontinue","continue"),
("inside the minute the probes go on","health",H+"eval.go","d.holdKeys[k] = true\n\t\t\t\tcontinue","d.holdKeys[k] = true"),
("no hold after a reconnect","health",H+"eval.go","|| unheard {","|| unheard && false {"),
("a switched off inbound alerts","health",H+"eval.go","stopped = stopped && t.in.Enabled && t.in.State","stopped = stopped && t.in.State"),
("live reason is lost","health",H+"eval.go",'c.params["error_detail"] = f.Detail',"_ = f.Detail"),
("probes speak over the stop","health",H+"eval.go",'if stopped || s.skipReason','if s.skipReason'),
("start far ahead heals","fleet",F+"inbound_failing.go","|| h.StartedAtUnix > now.Add(maxFuture).Unix() {","{"),
("each failure starts the minute anew","fleet",F+"inbound_failing.go","\t\t\t\tadded++\n\t\t\t\tf.Since = now.Unix()\n\t\t\t}","\t\t\t\tadded++\n\t\t\t}\n\t\t\tf.Since = now.Unix()"),
("running ends it at once","fleet",F+"inbound_failing.go",">= int64(store.InboundFailingAfter/time.Second) {",">= 0 {"),
("no bound","fleet",F+"inbound_failing.go","const maxFailingInbounds = 64","const maxFailingInbounds = 64000"),
("stopped stays","fleet",F+"inbound_failing.go","case agentv1.InboundRunState_INBOUND_RUN_STATE_STOPPED:\n\t\t\tcontinue","case agentv1.InboundRunState_INBOUND_RUN_STATE_STOPPED:"),
("relays are not told","fleet",F+"session_core.go","if len(out.Healed) > 0 {","if false {"),
("live list is not written","fleet",F+"session_core.go","for id, f := range state.Failing {\n\t\tview.Failing","for id, f := range map[string]failingInbound{} {\n\t\tview.Failing"),
("node page shows the stored state","fleet",F+"admin_node.go","ok && row.Enabled && row.State","ok && false && row.State"),
("http/3 of a stopped inbound","fleet",F+"admin_node.go",'ok && h.RunState == "active" {',"ok {"),
("http3_error is not sent","fleet",F+"admin_node.go","Http3Error: store.CleanClip(http3Error, 256)",'Http3Error: store.CleanClip("", 256)'),
("no crash words","web",W+"lib/inbound-error.ts",'  ["crash_stopped", /^crash_stopped\\b/i],\n',""),
("crash_held is not at the start","web",W+"lib/inbound-error.ts","/^crash_held\\b/i","/crash_held\\b/i"),
("node reason shows the code","web",W+"lib/node-status.ts",'["target", "crash_stopped", "crash_held"]','["target"]'),
("http/3 port is tcp","web",W+"lib/inbound-error.ts",'const text = inboundErrorText(t, error, { port });','const text = inboundErrorText(t, error, { port }).replace("udp", "tcp");'),
("http/3 line for a stopped server","web",W+"screens/node/profiles.tsx","i.state === InboundState.ACTIVE ? i.http3Error : \"\"","i.http3Error"),
("http/3 line is gone","web",W+"screens/node/profiles.tsx","{http3 && <p","{false && <p"),
]
def run(g):
    if g=="web": c="cd web && pnpm exec vitest run src/lib/inbound-error.test.ts src/lib/node-status.test.ts src/screens/node/profiles.test.tsx src/screens/node/profiles-tab.test.tsx"
    else: c="go test -count=1 -timeout 15m ./internal/panel/%s/"%g
    r=subprocess.run(["bash","-c",c],capture_output=True,text=True); return r.returncode,r.stdout+r.stderr
g=sys.argv[1]; part,of=map(int,sys.argv[2].split("/")); bad=0
rows=[b for b in B if b[0] in ("heal ignores start time","heal SQL ignores start time","http/3 of a stopped inbound") and b[1]==g]
rc,out=run(g); print("BASE",g,"ok" if rc==0 else "FAIL\n"+out[-3000:],flush=True); bad+=rc!=0
for n,_,f,o,w in rows:
    p=pathlib.Path(f); src=p.read_text()
    if src.count(o)!=1: print("NOPATCH",n,src.count(o),flush=True); bad+=1; continue
    p.write_text(src.replace(o,w)); rc,out=run(g); p.write_text(src)
    hits=[l.strip() for l in out.splitlines() if l.startswith("--- FAIL") or l.strip().startswith("FAIL ") or "declared and not used" in l or "build failed" in l]
    comp="build failed" in out
    print("BUILD" if comp else "CAUGHT" if rc else "MISSED",n,"|"," ; ".join(hits[:4])[:300],flush=True); bad+=comp or rc==0
sys.exit(bad>0)
