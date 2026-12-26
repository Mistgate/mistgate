# sizes of the functions of two wasm files, compared by name
import sys, collections, re
def leb(b,i):
    r=s=0
    while True:
        x=b[i]; i+=1; r|=(x&127)<<s; s+=7
        if x<128: return r,i
def load(p):
    b=open(p,'rb').read(); i=8; imp=0; code=[]; names={}; sec={}
    while i<len(b):
        t=b[i]; n,j=leb(b,i+1); e=j+n; sec[t]=sec.get(t,0)+n
        if t==2:
            c,k=leb(b,j)
            for _ in range(c):
                l,k=leb(b,k); k+=l; l,k=leb(b,k); k+=l; kind=b[k]; k+=1
                if kind==0: imp+=1; _,k=leb(b,k)
                elif kind==2 or kind==1:
                    if kind==1: k+=1
                    f=b[k]; _,k=leb(b,k+1)
                    if f&1: _,k=leb(b,k)
                else: k+=2
        elif t==10:
            c,k=leb(b,j)
            for _ in range(c): l,k=leb(b,k); code.append(l); k+=l
        elif t==0:
            l,k=leb(b,j); nm=b[k:k+l]; k+=l
            if nm==b'name':
                while k<e:
                    st=b[k]; sz,k=leb(b,k+1); q=k+sz
                    if st==1:
                        c,k=leb(b,k)
                        for _ in range(c):
                            ix,k=leb(b,k); l,k=leb(b,k); names[ix]=b[k:k+l].decode('utf8','replace'); k+=l
                    k=q
        i=e
    d=collections.Counter()
    for x,s in enumerate(code): d[names.get(x+imp,'?%d'%x)]+=s
    return sec,d
(sa,a),(sb,b)=load(sys.argv[1]),load(sys.argv[2])
print("sections (10 code, 11 data):",{k:sb.get(k,0)-sa.get(k,0) for k in set(sa)|set(sb)})
diff={k:b.get(k,0)-a.get(k,0) for k in set(a)|set(b) if a.get(k,0)!=b.get(k,0)}
print("functions: total %+d, new %d, gone %d, changed %d"%(sum(diff.values()),sum(k not in a for k in diff),sum(k not in b for k in diff),sum(k in a and k in b for k in diff)))
pk=collections.Counter()
for k,v in diff.items(): pk[re.split(r'[.(\[]',k.rsplit('/',1)[-1])[0]]+=v
for k,v in sorted(pk.items(),key=lambda x:-abs(x[1]))[:15]: print("pkg %+8d %s"%(v,k))
for k,v in sorted(diff.items(),key=lambda x:-abs(x[1]))[:35]: print("%+8d %s %s"%(v,"new" if k not in a else "gone" if k not in b else "", k[:170]))
