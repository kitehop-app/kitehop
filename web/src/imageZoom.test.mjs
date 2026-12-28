import test from 'node:test'
import assert from 'node:assert/strict'
import {imageFrame,clampZoom,imageZoom} from './imageZoom.ts'

test('fit, zoom and rotated dimensions use the visible raster',()=>{
  const frame=(rotation,zoom)=>imageFrame(836,636,1600,800,rotation,zoom)
  assert.deepEqual(frame(0,1),{width:800,height:400,stageWidth:836,stageHeight:636})
  assert.deepEqual(frame(90,1),{width:600,height:300,stageWidth:836,stageHeight:636})
  assert.deepEqual(frame(270,2),{width:1200,height:600,stageWidth:1136,stageHeight:1236})
  assert.deepEqual(frame(180,.5),{width:400,height:200,stageWidth:836,stageHeight:636})
})

test('small images start at intrinsic size and zoom within limits',()=>{
  const frame=zoom=>imageFrame(500,730,100,50,0,clampZoom(zoom))
  assert.equal(frame(1).width,100)
  assert.equal(frame(1.5).width,150)
  assert.equal(frame(.05).width,25)
  assert.equal(frame(30).width,500)
})

test('a trackpad pinch ending outside the image releases wheel zoom',t=>{
  const view=Object.assign(new EventTarget(),{clientWidth:640,clientHeight:480,scrollLeft:0,scrollTop:0,
    getBoundingClientRect:()=>({left:0,top:0}),scrollTo(){},scrollBy(){}})
  const image=Object.assign(new EventTarget(),{naturalWidth:100,naturalHeight:100,style:{},parentElement:{style:{}},
    getBoundingClientRect:()=>({left:0,top:0,width:100,height:100})})
  const win=globalThis.window=new EventTarget()
  globalThis.ResizeObserver=class{observe(){}disconnect(){}}
  t.after(()=>{delete globalThis.window;delete globalThis.ResizeObserver})
  const mark={zoom:1,rotation:0,x:0,y:0}
  const controller=imageZoom(view,image,mark,()=>{})
  const wheel=()=>Object.assign(new Event('wheel',{cancelable:true}),{ctrlKey:true,deltaY:-40,clientX:25,clientY:25})
  view.dispatchEvent(new Event('gesturestart'))
  view.dispatchEvent(wheel())
  assert.equal(mark.zoom,1)
  win.dispatchEvent(new Event('gestureend'))
  view.dispatchEvent(wheel())
  assert(mark.zoom>1)
  controller.close()
  const last=mark.zoom
  view.dispatchEvent(wheel())
  assert.equal(mark.zoom,last)
})
