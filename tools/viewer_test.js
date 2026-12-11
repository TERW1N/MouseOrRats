// Exercise the offline reader and the exact JavaScript injected by live_viewer.py.
// No HTTP server or browser is needed for the exchange and map-memory regression.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const html = fs.readFileSync(path.join(__dirname, 'viewer.html'), 'utf8');
const live = fs.readFileSync(path.join(__dirname, 'live_viewer.py'), 'utf8');
const script = html.slice(html.indexOf('function blank()'), html.indexOf('function table('));
const renderer = html.slice(html.indexOf('function position('), html.indexOf('function resize('));
const ingest = live.slice(live.indexOf('  function ingestLines('), live.indexOf('  async function pullChunk('));
const scope = vm.createContext({assert});
vm.runInContext(`
const key = p => p.join(',');
let memory, priorRound, frames=[], index=-1, byTurn=new Map();
const cx=5, cy=6, scale=20, width=80, height=80;
const paints=[];
const ctx=new Proxy({}, {get(t, k) {
  if(k==="fillRect") return (...args)=>paints.push([t.fillStyle,...args]);
  if(k==="strokeRect") return (...args)=>paints.push([t.strokeStyle,...args]);
  return t[k] || (()=>{});
}});
${script}
${renderer}
${ingest}
function rec(kind, turnNo, rawResp, roundId="r", httpStatus=200) {
  return JSON.stringify({kind,turnNo,rawResp,roundId,httpStatus,ts:new Date(turnNo*1500).toISOString()});
}
const arena=(t,id="r")=>rec("arena",t,{roundId:id,turnNo:t,cells:[[2,3]],walls:[[7,8]],
  ...(t===3 ? {evacuationCells:[[5,6],[5,6]]} : {})},id);
const log=(message,t)=>({message,time:new Date(t*1500-15).toISOString()});
const lines=[log("mouse a fell into a hatch at [2 3]",3),log("mouse b teleported [7,8] -> [9 10]",3),log("mouse c hit by rolling ball at [11 12]",3)];
const chunk=rec("logs",3,lines);
const repeat=rec("logs",4,lines);
function check() {
  assert.equal(memory.evacuationCells.size,1);
  assert.equal(key(knownExits(memory)[0]),"5,6");
  assert.equal(memory.grid.get("5,6").wall,false);
  assert.equal(memory.traps.size,2);
  assert.equal(memory.traps.get("2,3").again,8);
  assert.equal(memory.traps.get("7,8").type,"teleport");
  assert.equal(memory.grid.get("7,8").wall,true);
  assert.equal(memory.traps.has("9,10"),false);
}
const secondPoll=rec("arena",3,{roundId:"r",turnNo:3,cells:[[2,3]],walls:[[7,8]]});
const offline=readFrames([arena(3),secondPoll,chunk,arena(4),repeat,rec("logs",4,[log("hatch at [0 0]",4)],"r",400)].join("\\n"));
for(const f of offline) accumulate(f);
check();
frames=offline;index=1;draw();
assert.ok(paints.some(([color,x,y,w,h])=>color==="#80c849" && x===31 && y===31 && w===18 && h===18));
assert.ok(paints.some(([color])=>color==="#b5ff64"));
frames=[];index=-1;
memory=null;priorRound=null;
ingestLines(secondPoll);index=0;accumulate(frames[index]);
assert.equal(memory.evacuationCells.size,0);
ingestLines(arena(3));
assert.equal(ingestLines(chunk).updatedLast,true);
check();
ingestLines(arena(4));index=1;accumulate(frames[index]);ingestLines(repeat);
check();
ingestLines(arena(1,"next"));index=2;accumulate(frames[index]);
assert.equal(memory.traps.size,0);
assert.equal(knownExits(memory).length,0);
`, scope);
