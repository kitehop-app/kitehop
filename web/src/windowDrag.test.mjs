import test from 'node:test'
import assert from 'node:assert/strict'
import {caption, installWindowDrag} from './windowDrag.ts'

// Supply just the hit-test and event surfaces used by the loopback page.
class Target {
  isConnected = true
  clientWidth = 300
  clientLeft = 0
  clientTop = 0
  clientHeight = 40
  getBoundingClientRect() {return {top:0,left:0}}
  constructor(...path) {this.path = path}
  matches(selector) {return selector.split(',').includes(this.path[0])}
  closest(selector) {return selector.split(',').some(s=>this.path.includes(s)) ? this : null}
}

function fixture(t, platform='mac') {
  const calls = [], listeners = new Map()
  const runtime = {environment:{OS:'darwin'},invoke:message=>calls.push(message)}
  const controller = new AbortController()
  const addEventListener = (name,fn,{signal}) => listeners.set(name,e=>{if(!signal.aborted)fn(e)})
  globalThis.window = {addEventListener,getComputedStyle:()=>({paddingTop:'36px'})}
  window.top = window
  window.chrome = {webview:{postMessage:message=>calls.push(message)}}
  globalThis.document = {addEventListener,documentElement:{classList:{contains:name=>name===platform}},querySelector:()=>null}
  globalThis.Element = Target
  t.after(()=>{delete globalThis.window;delete globalThis.document;delete globalThis.Element})
  installWindowDrag(controller.signal)
  const fire = (name,fields={}) => {
    const e = {isTrusted:true,buttons:1,detail:1,button:0,clientX:name==='mousemove'?20:10,clientY:10,target:new Target('.top'),
      preventDefault(){this.defaultPrevented=true},...fields}
    listeners.get(name)(e)
    return !!e.defaultPrevented
  }
  return {controller,runtime,calls,fire}
}

test('a drag needs a native Mac window, a real primary press and one move', t=>{
  const {controller,runtime,calls,fire} = fixture(t)
  fire('mousedown')
  window._wails = runtime // Wails injects the bridge after page load.
  fire('mousemove')
  for (const fields of [{button:2},{buttons:0},{detail:2},{ctrlKey:true},{isTrusted:false},{defaultPrevented:true}]) {
    fire('mousedown',fields)
    fire('mousemove')
  }
  for (const os of ['linux','windows']) {
    runtime.environment.OS = os
    fire('mousedown')
    fire('mousemove')
  }
  runtime.environment.OS = 'darwin'
  assert.deepEqual(calls,[])
  for (const path of [['.top'],['svg','.brand'],['h1','.top'],['.sidebar-head'],['.reader-bar'],['.tab-row'],['.tabstrip'],['main']]) {
    assert.equal(fire('mousedown',{target:new Target(...path)}),true)
    fire('mousemove')
    fire('mousemove')
    fire('mouseup')
  }
  controller.abort()
  fire('mousedown')
  fire('mousemove')
  assert.deepEqual(calls,Array(8).fill('wails:drag'))
})

test('controls, content and interrupted gestures never move the window', t=>{
  const {runtime,calls,fire} = fixture(t)
  window._wails = runtime
  for (const path of [['svg','button','.top'],['input','.top'],['button','.sidebar-head'],['.tab','.tabstrip'],['.thread','main'],['.shot-surface'],['.top','[inert]']]) {
    assert.equal(fire('mousedown',{target:new Target(...path)}),false)
    fire('mousemove')
  }
  assert.equal(fire('mousedown',{target:new Target('.tabstrip'),clientY:41}),false)
  assert.equal(fire('mousedown',{target:new Target('main'),clientY:36}),false)
  assert.equal(fire('mousedown',{target:new Target('.tabstrip'),clientX:300}),false)
  for (const end of ['blur','mouseup','mouseleave']) {
    fire('mousedown')
    fire(end,{buttons:0})
    fire('mousemove')
  }
  for (const fields of [{buttons:0},{isTrusted:false}]) {
    fire('mousedown')
    fire('mousemove',fields)
    fire('mousemove')
  }
  const target = new Target('.reader-bar')
  fire('mousedown',{target})
  target.isConnected=false
  fire('mousemove')
  fire('mousedown')
  document.querySelector = selector=>selector==='dialog[open]' ? {} : null
  fire('mousemove')
  assert.equal(fire('mousedown'),false)
  document.querySelector = ()=>null
  fire('mousemove')
  assert.deepEqual(calls,[])
})

test('a small tremor is ignored but a pressed pointer leaving the header can drag',t=>{
  const {runtime,calls,fire}=fixture(t)
  window._wails=runtime
  const boot=new Target('.boot')
  boot.clientHeight=300
  assert.equal(fire('mousedown',{target:boot,clientY:44}),false)
  const main=new Target('main')
  main.getBoundingClientRect=()=>({top:50,left:0})
  assert.equal(fire('mousedown',{target:main,clientY:60}),false)
  assert.equal(fire('mousedown',{target:boot,clientY:39}),true)
  fire('mousemove',{clientX:10,clientY:39})
  fire('mousemove',{clientX:11,clientY:39})
  assert.deepEqual(calls,[])
  fire('mouseleave',{buttons:1})
  fire('mousemove',{clientY:-2})
  assert.deepEqual(calls,['wails:drag'])
  fire('mousedown')
  fire('mousemove',{defaultPrevented:true})
  fire('mousemove')
  assert.equal(calls.length,1)
})

test('Windows headers drag and toggle the native window, leaving buttons and tabs alone',t=>{
  const {calls,fire}=fixture(t,'windows')
  for (const path of [['.top'],['.tab-row'],['.tabstrip'],['svg','.brand']]) {
    const target=new Target(...path)
    fire('mousedown',{target})
    fire('mousemove')
    fire('mouseup')
    fire('dblclick',{target})
  }
  assert.deepEqual(calls, Array(4).fill(['wails:drag','kitehop:maximize']).flat())
  calls.length=0
  for (const path of [['svg','button','.caption'],['.tab','.tabstrip'],['.connection','button','.top'],['.shot-surface']]) {
    const target=new Target(...path)
    fire('mousedown',{target})
    fire('mousemove')
    fire('dblclick',{target})
  }
  fire('dblclick',{isTrusted:false})
  document.querySelector=()=>({})
  fire('dblclick')
  assert.deepEqual(calls,[])
  for (const action of ['minimize','maximize','close']) caption(action)
  window.top={}
  caption('close')
  assert.deepEqual(calls,['kitehop:minimize','kitehop:maximize','kitehop:close'])
})

test('a WebView on its own does not enable Windows controls', t=>{
  const {calls}=fixture(t,'')
  caption('close')
  assert.deepEqual(calls,[])
})
