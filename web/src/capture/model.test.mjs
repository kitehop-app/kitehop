// node --test src/capture/model.test.mjs
import {test} from 'node:test'
import assert from 'node:assert/strict'
import {between,clamp,fit,highlight,hitMark,initial,inside,paint,rasterSize,record,step,toPNG,windowAt} from './model.ts'

const screen = {x:0,y:0,width:1600,height:1000}
const crop = {x:100,y:80,width:500,height:340}
const red = {kind:'arrow',color:'red',weight:3,from:{x:109,y:131},to:{x:250,y:280}}

test('frontmost window wins, clipped to display, with exclusive bottom/right edges',()=>{
  const front = {x:-40,y:-30,width:400,height:330}
  const all = [front,crop]
  assert.deepEqual(windowAt({x:110,y:99},all,screen),{x:0,y:0,width:360,height:300})
  assert.deepEqual(windowAt({x:360,y:90},all,screen),crop)
  assert.deepEqual(windowAt({x:110,y:300},all,screen),crop)
  assert.deepEqual(windowAt({x:999,y:890},all,screen),screen)
  assert.deepEqual(windowAt({x:100,y:120},[],screen),screen)
})

test('reverse drag can reach every pixel without spilling outside the display',()=>{
  const a = clamp({x:3000,y:2000},screen), b = clamp({x:-80,y:-1},screen)
  assert.deepEqual(between(a,b),screen)
  assert.deepEqual(between(b,a),screen)
  assert.equal(inside(screen,a),false)
  assert.equal(inside(screen,b),true)
})

test('annotation and color edits undo independently, a new edit discards redo',()=>{
  const selection = record(initial,{crop,marks:[]})
  const drawn = record(selection,{crop,marks:[red]})
  const colored = record(drawn,{crop,marks:[{...red,color:'blue'}]})
  const back = step(colored,false)
  assert.equal(back.present.marks[0].color,'red')
  assert.deepEqual(step(back,true),colored)
  assert.deepEqual(step(back,false).present,selection.present)
  assert.equal(record(back,{crop,marks:[]}).future.length,0)
  assert.deepEqual(step(selection,false).present,initial.present)
  assert.deepEqual(step(initial,false),initial)
  assert.deepEqual(step(initial,true),initial)
})

test('preview and export share all annotation paths, including both arrow wings',()=>{
  const calls=[]
  const c = new Proxy({}, {get:(_,key)=>(...args)=>calls.push([key,...args])})
  paint(c,['line','arrow','pen','rect','ellipse','text'].map(kind=>({...red,kind,points:[{x:150,y:155}],text:'备注'})))
  assert.equal(calls.filter(([name])=>name==='stroke').length,5)
  assert.equal(calls.filter(([name])=>name==='lineTo').length,6)
  assert.deepEqual(calls.find(([name])=>name==='rect'),['rect',109,131,141,149])
  assert.ok(calls.find(([name])=>name==='ellipse'))
  assert.deepEqual(calls.at(-1),['fillText','备注',109,131])
})

test('encode only original crop pixels and clear buffers on both success and failure',async t=>{
  const original = {id:'original',naturalWidth:1600,naturalHeight:1000}
  const calls=[]
  const c = new Proxy({}, {get:(_,key)=>(...args)=>calls.push([key,...args])})
  const canvas = {
    getContext:()=>c,
    toBlob(resolve,type){
      assert.equal(type,'image/png')
      assert.equal(canvas.width,500)
      assert.equal(canvas.height,340)
      resolve(new Blob(['img'],{type}))
    }
  }
  globalThis.document={createElement:()=>canvas}
  t.after(()=>{delete globalThis.document})
  const blob = await toPNG(original,crop,[red])
  assert.equal(blob.type,'image/png')
  assert.deepEqual(calls[0],['drawImage',original,100,80,500,340,0,0,500,340])
  assert.deepEqual(calls[1],['translate',-100,-80])
  assert.equal(canvas.width,0)
  assert.equal(canvas.height,0)
  canvas.toBlob = fn=>fn(null)
  await assert.rejects(toPNG(original,crop,[]))
  assert.equal(canvas.width,0)
  assert.equal(canvas.height,0)
})

test('fit preserves aspect ratio and centers the image in the measured content box',()=>{
  assert.deepEqual(fit({width:1200,height:800},2400,1600),{scale:.5,x:0,y:0})
  assert.deepEqual(fit({width:1200,height:400},2400,1600),{scale:.25,x:300,y:0})
  assert.deepEqual(fit({width:600,height:800},2400,1600),{scale:.25,x:0,y:200})
  for (const bad of [0,-2,NaN,Infinity]) {
    assert.equal(fit({width:800,height:bad},1200,800),undefined)
    assert.equal(fit({width:800,height:500},bad,800),undefined)
  }
})

test('preview bounds apply to both total area and the longest edge',()=>{
  for (const [w,h] of [[2400,1600],[20000,600],[300,40000],[7680,4320]]) {
    for (const limit of [8_000_000,16_000_000]) {
      const {width,height} = rasterSize(w,h,limit)
      assert.ok(width>0 && height>0 && width<=8192 && height<=8192 && width*height<=limit)
    }
  }
})

test('invalid window metadata is ignored and never used as a PNG crop',async()=>{
  for (const bad of [null,undefined,{...crop,width:NaN},{...crop,x:Infinity},{...crop,height:-1},
      {...crop,x:100.3},{...crop,width:200.4},{...crop,height:.2},{...crop,height:0}]){
    assert.deepEqual(windowAt({x:101,y:80},[bad,crop],screen),crop)
    await assert.rejects(toPNG({naturalWidth:1600,naturalHeight:1000},bad,[]),/crop/)
  }
  await assert.rejects(toPNG({naturalWidth:500,naturalHeight:1000},crop,[]),/crop/)
})

test('identical crop does not consume an undo step or replace redo',()=>{
  const h=record(initial,{crop,marks:[]})
  assert.equal(record(h,{crop:{...crop},marks:h.present.marks}),h)
})

test('hit testing follows rounded strokes and focus includes both arrow wings',()=>{
  let box
  const ctx = {
    save(){},restore(){},resetTransform(){},beginPath(){},moveTo(){},lineTo(){},setLineDash(){},
    isPointInStroke(){return this.lineCap==='round' && this.lineJoin==='round'},
    strokeRect(x,y,w,h){box={x,y,width:w,height:h}},
    measureText(){return {width:25}},
  }
  const m={...red,from:{x:20,y:50},to:{x:250,y:50},weight:6}
  assert.equal(hitMark(ctx,[m],{x:20,y:50},4),0)
  highlight(ctx,m,1)
  assert.ok(box.y<35 && box.y+box.height>65)
  highlight(ctx,{...m,kind:'text',text:'Hi',to:{x:0,y:0}},1)
  assert.equal(box.x,15)
  assert.equal(box.y,45)
})
