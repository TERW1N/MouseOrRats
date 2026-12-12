#!/usr/bin/env python3
"""Offline metrics for one *contiguous* JSONL segment; never opens network."""
import argparse, collections, datetime, json, math, re, statistics

DIRS = (1, -1, 1024, -1024)
def key(p):
    return p[0] + p[1] * 1024
def coord(k):
    return (k % 1024, k // 1024)
def dist(a, b):
    return math.dist(coord(a), coord(b))
def median(xs):
    return round(statistics.median_high(xs), 5) if xs else None
def stats(samples):
    exact = [u for l, u in samples if l == u]
    return dict(n=len(samples), median_lo=median([l for l, _ in samples]),
                median_hi=median([u for _, u in samples]), exact_n=len(exact),
                exact_median=median(exact), wholly_in_1p5_to_1p8=sum(1.5<=l and u<=1.8 for l,u in samples))

def obs_path(a, floor):
    q = collections.deque([a])
    seen = {a: 0}
    while q:
        n = q.popleft()
        if seen[n] == 140:
            continue
        for off in DIRS:
            c = n+off
            if c in floor and c not in seen:
                seen[c] = seen[n]+1
                q.append(c)
    return seen

def optimistic(a,b,maxsteps,wall,size):
    q = collections.deque([(a,0)])
    seen = {a}
    bx,by = coord(b)
    while q:
        n,d = q.popleft()
        if n == b:
            return d
        for off in DIRS:
            c=n+off
            x,y=coord(c)
            if (not (0<=x<size[0] and 0<=y<size[1]) or c in seen or c in wall
                or d+1+abs(x-bx)+abs(y-by)>maxsteps):
                continue
            seen.add(c)
            q.append((c,d+1))
    raise ValueError("observed path was not open on optimistic map")

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("log")
    p.add_argument("--lo", type=int, default=1)
    p.add_argument("--hi", type=int, default=900)
    p.add_argument("--anchors", type=int, default=160)
    p.add_argument("--courier", help="tracked own mouse UUID")
    args=p.parse_args()
    floor, wall, spawn = set(),set(),set()
    firstfloor, firstwall = {},{}
    states = {}
    ball_active = collections.Counter()
    ball_unique, first_item, any_item = set(),collections.defaultdict(set),collections.defaultdict(set)
    log_traps, certain_own_deaths = collections.defaultdict(set),set()
    logs_seen=dict()
    log_first,last,first_arena_ts,last_record_ts = None,None,None,None
    owned_ids=set()
    observed_exit, observed_exit_zone, min_alive = None,None,None
    courier=[]
    with open(args.log,encoding="utf-8") as handle:
        for i,l in enumerate(handle,1):
            obj=json.loads(l)
            t,k,a=obj.get("turnNo"),obj.get("kind"),obj.get("rawResp")
            if type(t) is not int or not args.lo<=t<=args.hi:
                continue
            if obj.get("ts"):
                last_record_ts=datetime.datetime.fromisoformat(obj["ts"])
            ok = 200 <= (obj.get("httpStatus") or 0) < 300 and not obj.get("parseErr")
            if k=="logs" and ok and isinstance(a,list):
                for v in a:
                    if isinstance(v,dict):
                        logs_seen.setdefault((v.get("time"),v.get("message")),(i,t))
                continue
            if k!="arena" or not ok or not isinstance(a,dict) or a.get("turnNo")!=t or not a.get("size"):
                continue
            size=a["size"]; center=key([size[0]//2,size[1]//2])
            if size != [823,823]:
                raise ValueError("this calibration only implements the 823x823 arena")
            if log_first is None:
                log_first=[t,i]
                if obj.get("ts"):
                    first_arena_ts=datetime.datetime.fromisoformat(obj["ts"])
            last=[t,i]
            visible_exit = a.get("evacuationCells") or []
            if observed_exit_zone is None and visible_exit:
                observed_exit_zone=[t,i]
            if observed_exit is None and any(key(c)==center for c in visible_exit):
                observed_exit=[t,i]
            for c in a.get("respawnCells") or []:
                if isinstance(c,list) and len(c)==2:
                    spawn.add(key(c))
            masks={"coins":set(map(key,a.get("coins") or [])),"cheese":set(map(key,a.get("cheese") or [])),
                   "nonempty_bag":{key(v["position"]) for v in a.get("bags") or []
                       if any(v.get(k,0)>0 for k in ("coins","cheese","boots","belt","armor","cap"))}}
            for v in a.get("traps") or []:
                if v.get("type")=="ball":
                    status="omitted" if "active" not in v else str(v["active"]).lower()
                    q=(t, tuple(v["position"]), v.get("facing"), status)
                    if q not in ball_unique:
                        ball_unique.add(q); ball_active[status]+=1
                else:
                    masks.setdefault("visible_trap:"+str(v.get("type")),set()).add(key(v["position"]))
            for typ,pts in masks.items():
                any_item[typ].update(pts)
            for c in a.get("cells") or []:
                k=key(c)
                if k not in floor:
                    floor.add(k)
                    firstfloor[k]=[t,i]
                    for typ,pts in masks.items():
                        if k in pts:
                            first_item[typ].add(k)
            for c in a.get("walls") or []:
                k=key(c)
                if k not in wall:
                    wall.add(k)
                    firstwall[k]=[t,i]
            for m in a.get("mice") or []:
                owned_ids.add(m["id"])
                r=dist(key(m["position"]),center)
                v=[r,t,i,m["position"],(m.get("pocket") or {}).get("coins")]
                if min_alive is None or v[0]<min_alive[0]:
                    min_alive=v
                if args.courier and m["id"]==args.courier:
                    courier.append([t,i,m["position"],m["hp"],m["speed"],m["pocket"],m["equipment"]])
            for mv in a.get("moves") or []:
                if mv.get("alive") is False:
                    certain_own_deaths.add((t,mv["mouseId"],mv.get("reason")))
    if not floor:
        raise ValueError("no observed floor")
    conflicts=floor & wall
    floor-=conflicts; wall-=conflicts
    # The set pose may omit spawn-room identifiers; always report the mask size.
    limit=size[0]//2-25
    hist=collections.Counter(); pinches=[]
    for n in sorted(floor):
        if n in spawn or dist(n,center)>=limit:
            continue
        for a,b in ((1,1024),(1024,1)):
            if n-a not in floor or n+a not in floor:
                continue
            l,h=n-b,n+b
            while l in floor: l-=b
            while h in floor: h+=b
            if l+b!=n or l not in wall or h not in wall:
                continue
            w=(h-l)//b-1
            hist[w]+=1
            if w==1:
                pinches.append([coord(n),"EW" if a==1 else "NS",firstfloor[n],
                    firstfloor[n-a],firstfloor[n+a],firstwall[n-b],firstwall[n+b]])
    anchors=sorted((a for a in floor if dist(a,center)<limit),
                   key=lambda a:(a*2654435761) % (1<<32))
    samples=collections.defaultdict(list); detours=[]
    for a in anchors[:args.anchors]:
        reachable=obs_path(a,floor)
        for lo,hi in ((15,25),(25,35),(35,45)):
            b=next((b for b in anchors if b in reachable and lo<=dist(a,b)<hi),None)
            if b is None: continue
            upper=reachable[b]; lower=optimistic(a,b,upper,wall,size); d=dist(a,b)
            samples[f"{lo}-{hi}"].append((lower/d,upper/d))
            if lower>=80:
                detours.append([coord(a),coord(b),lower,upper,round(d,3)])
    death_candidates=[]
    for (ts,msg), (l,t) in logs_seen.items():
        event=datetime.datetime.fromisoformat(ts) if ts else None
        if not msg or (event and first_arena_ts and event<first_arena_ts):
            continue
        m=re.match(r"mouse (\S+)",msg)
        if (m and m[1] in owned_ids and event and (not last_record_ts or event<=last_record_ts)
            and re.search(r"died at|died from overstaying|fell into a hatch.*and died|was killed by a hit|was crushed by a rolling ball",msg)):
            death_candidates.append((event,m[1],msg))
        for pat,kind in ((r"fell into a hatch at \[(\d+) (\d+)\]","hatch"),
                         (r"teleported \[(\d+) (\d+)\] ->","teleporter_entrance")):
            m=re.search(pat,msg)
            if m:
                log_traps[kind].add(key([int(m[1]),int(m[2])]))
    grouped=collections.defaultdict(list)
    for event, id_, msg in sorted(death_candidates):
        g=grouped[id_]
        if g and (event-g[-1][0]).total_seconds()<=0.003:
            g[-1][1].append(msg)
        else:
            g.append((event,[msg]))
    typed=collections.Counter()
    for g in grouped.values():
        for _, msgs in g:
            predicates=(("S",lambda s:"died from overstaying" in s),
                        ("H",lambda s:"fell into a hatch" in s and "and died" in s),
                        ("E",lambda s:"was killed by a hit" in s),
                        ("B",lambda s:"was crushed by a rolling ball" in s))
            typed[next((label for label, f in predicates if any(map(f,msgs))),"U")]+=1
    result=dict(visible_frames_from=log_first,visible_frames_to=last,
        floor=len(floor),wall=len(wall),floor_fraction=len(floor)/(len(floor)+len(wall)),
        conflicts=len(conflicts),respawn_mask=len(spawn),cross_sections=sum(hist.values()),
        width_counts=dict(hist),pinches=pinches,first_exit_observed=observed_exit, first_any_exit_zone_observed=observed_exit_zone,
        min_alive_arena_snapshot=min_alive, route_bounds=stats([v for vs in samples.values() for v in vs]),
        route_bins={k:stats(v) for k,v in samples.items()},detour_examples=detours[:10],
        items_on_first_floor_sighting={k:len(v & floor) for k,v in first_item.items()},
        observed_item_coordinates={k:len(v & floor) for k,v in any_item.items()},
        triggered_trap_coords_since_first_arena={k:{"unique":len(v),"overlap_observed_floor":len(v & floor)} for k,v in log_traps.items()},
        ball_state_snapshot_counts=dict(ball_active), typed_own_death_log_events=dict(typed), readback_death_reasons=dict(collections.Counter(x[2] for x in certain_own_deaths)))
    if args.courier:
        result["courier_snapshots"]=courier
    print(json.dumps(result,ensure_ascii=False,indent=2))
if __name__=="__main__": main()
