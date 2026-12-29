import test from 'node:test'
import assert from 'node:assert/strict'
import {editMark,frame,geometric,rotationGrip} from './transform.ts'
import {hitMark,initial,paint,record,step} from './model.ts'

const crop={x:20,y:30,width:800,height:500}
const shape=Object.freeze({kind:'rect',color:'#4268e7',weight:4,
  from:Object.freeze({x:300,y:250}),to:Object.freeze({x:100,y:150})})
const apply=(source,handle,dx,dy,shift=false,scale=1)=>
  editMark({source,index:0,handle},{x:200,y:100},{x:200+dx,y:100+dy},crop,scale,shift)
const near=(a,b)=>assert.ok(Math.abs(a-b)<1e-6,a+' != '+b)
function corner(m,sx,sy) {
  const {x,y,width,height,angle}=frame(m)
  return [x+sx*width/2*Math.cos(angle)-sy*height/2*Math.sin(angle),
    y+sx*width/2*Math.sin(angle)+sy*height/2*Math.cos(angle)]
}

test('same tool skips a newer crossing stroke and tests the rotated path',()=>{
  // Transform vertices when the path is built, as Canvas does. The
  // stroke must remain hit-testable after restoring the drawing state.
  const identity=(x,y)=>[x,y]
  const stack=[],strokes=[]
  let project=identity,vertices=[]
  const c={
    save(){stack.push(project)},restore(){project=stack.pop()},resetTransform(){project=identity},
    translate(dx,dy){const prev=project;project=(x,y)=>prev(x+dx,y+dy)},
    rotate(a){const prev=project;project=(x,y)=>prev(x*Math.cos(a)-y*Math.sin(a),x*Math.sin(a)+y*Math.cos(a))},
    beginPath(){vertices=[]},
    rect(x,y,w,h){vertices=[project(x,y),project(x+w,y),project(x+w,y+h),project(x,y+h)]},
    ellipse(x,y,rx,ry){
      vertices=Array.from({length:120},(_,i)=>project(x+rx*Math.cos(i*Math.PI/60),y+ry*Math.sin(i*Math.PI/60)))
    },
    isPointInStroke(x,y){
      return vertices.some(([a,b],i)=>{
        const [u,v]=vertices[(i+1)%vertices.length]
        const dx=u-a,dy=v-b
        const t=Math.max(0,Math.min(1,((x-a)*dx+(y-b)*dy)/(dx*dx+dy*dy)))
        return Math.hypot(x-a-t*dx,y-b-t*dy)<=this.lineWidth/2
      })
    },
    stroke(){strokes.push(vertices)}
  }
  const rotated={...shape,angle:Math.PI/3}
  const marks=[rotated,{...rotated,kind:'ellipse'}]
  const edge={x:150,y:200-50*Math.sqrt(3)}
  assert.equal(hitMark(c,marks,edge,5,'rect'),0)
  assert.equal(hitMark(c,marks,edge,5,'arrow'),-1)
  assert.equal(hitMark(c,marks,edge,5),1)
  assert.equal(hitMark(c,marks,{x:100,y:200},5),-1)
  assert.equal(hitMark(c,marks,{x:200,y:200},5),-1)
  paint(c,[rotated])
  strokes[0][0].forEach((v,k)=>near(v,corner(rotated,-1,-1)[k]))
  assert.equal(stack.length,0)
  assert.equal(project,identity)
  assert.deepEqual(['line','arrow','rect','ellipse','text','pen','select'].map(geometric),
    [true,true,true,true,false,false,false])
})

test('click and subpixel jitter do not create an undo entry; gestures use their original frame',()=>{
  assert.equal(apply(shape,'move',3,0,false,.5),shape)
  const a=apply(shape,'move',8,10)
  const b=apply(shape,'move',20,30)
  assert.deepEqual(a.from,{x:308,y:260})
  assert.deepEqual(b.to,{x:120,y:180})
  const drawn=record(initial,{crop,marks:[shape]})
  const result=record(drawn,{crop,marks:[b]})
  assert.equal(step(result,false).present.marks[0],shape)
  assert.equal(step(step(result,false),true).present.marks[0],b)
  const edge=apply(shape,'move',-800,-900)
  assert.deepEqual(edge.to,{x:crop.x,y:crop.y})
  assert.equal(apply(edge,'move',-10,-20),edge)
})

test('rotating about the centre snaps by 15 degrees on request and preserves style',()=>{
  const rotated=apply(shape,'rotate',100,100)
  near(frame(rotated).angle,Math.PI/2)
  near(frame(rotated).x,200)
  near(frame(rotated).y,200)
  assert.equal(rotated.weight,4)
  assert.equal(rotated.color,shape.color)
  near(apply(shape,'rotate',49,10,true).angle,Math.PI/6)
  assert.equal(apply(shape,'rotate',0,100),shape)
})

test('every box handle fixes the opposite point, including after reverse drawing and rotation',()=>{
  for (const kind of ['rect','ellipse']) for(const angle of [0,.47,Math.PI/2,-2.6]){
    const original={...shape,kind,angle}
    for (const handle of ['nw','n','ne','e','se','s','sw','w']){
      const resized=apply(original,handle,16,27)
      const i=handle.includes('e')?-1:handle.includes('w')?1:0
      const j=handle.includes('s')?-1:handle.includes('n')?1:0
      corner(resized,i,j).forEach((v,k)=>near(v,corner(original,i,j)[k]))
      if(!i) near(frame(resized).width,200)
      if(!j) near(frame(resized).height,100)
      near(frame(resized).angle,angle)
    }
  }
})

test('proportional resize at a boundary keeps the original anchor and cannot collapse',()=>{
  const original={...shape,angle:.21}
  const larger=apply(original,'se',2000,3000,true)
  const f=frame(larger)
  near(f.width/f.height,2)
  corner(larger,-1,-1).forEach((v,i)=>near(v,corner(original,-1,-1)[i]))
  for(const i of [-1,1]) for(const j of [-1,1]){
    const [x,y]=corner(larger,i,j)
    assert.ok(x>=crop.x-1e-6 && x<=crop.x+crop.width+1e-6)
    assert.ok(y>=crop.y-1e-6 && y<=crop.y+crop.height+1e-6)
  }
  assert.equal(frame(apply(shape,'nw',900,1000,false,.5)).width,8)
})

test('line and arrow preserve direction and each tip can be adjusted separately',()=>{
  for(const kind of ['line','arrow']){
    const m={...shape,kind,from:{x:100,y:200},to:{x:300,y:200}}
    const turn=apply(m,'rotate',100,100)
    near(turn.from.x,200)
    near(turn.from.y,100)
    near(turn.to.y,300)
    assert.deepEqual(apply(m,'to',-10,15).to,{x:290,y:215})
    assert.equal(apply(m,'from',200,0),m)
    assert.deepEqual(apply(m,'from',-300,-200).from,{x:20,y:30})
  }
})

test('free corner resize continues along the unblocked axis at a crop edge',()=>{
  for (const kind of ['rect','ellipse']) {
    const touching={...shape,kind,from:{x:620,y:130},to:{x:820,y:230}}
    const close={...shape,kind,from:{x:610,y:130},to:{x:810,y:230}}
    assert.deepEqual(apply(touching,'se',2,150).to,{x:820,y:380})
    assert.deepEqual(apply(close,'se',200,200).to,{x:820,y:430})
    assert.equal(apply(touching,'se',2,150,true),touching)
    const turned={...shape,kind,from:{x:670,y:130},to:{x:870,y:230},angle:Math.PI/2}
    const fit=apply(turned,'ne',2,-70)
    near(frame(fit).width,130)
    near(frame(fit).height,100)
    corner(fit,-1,1).forEach((v,k)=>near(v,corner(turned,-1,1)[k]))
    const cx=820-75*Math.SQRT2
    const diagonal={...shape,kind,from:{x:cx-50,y:150},to:{x:cx+50,y:350},angle:Math.PI/4}
    for (const dy of [100,-100]) {
      const slide=apply(diagonal,'ne',2,dy)
      near(corner(slide,1,-1)[0],820)
      near(frame(slide).width,100+(dy===100?49:-49)*Math.SQRT2)
      corner(slide,-1,1).forEach((v,k)=>near(v,corner(diagonal,-1,1)[k]))
    }
  }
})

test('a clipped endpoint can slide and re-enter without jumping',()=>{
  for (const kind of ['line','arrow']) for (const handle of ['from','to']) {
    const m={...shape,kind,[handle]:{x:200,y:0}}
    assert.deepEqual(apply(m,handle,10,0)[handle],{x:210,y:0})
    assert.equal(apply(m,handle,0,-10),m)
    assert.deepEqual(apply(m,handle,0,10)[handle],{x:200,y:10})
  }
})

test('the rotation grip stays visible on full-screen frames and avoids the toolbar',()=>{
  const view={width:1000,height:700}
  const full={x:500,y:350,width:980,height:680,angle:0}
  for (const box of [full,{...full,angle:Math.PI/2},{...full,angle:.21,width:1500,height:1480},
    {x:6,y:6,width:26,height:26,angle:0}]) {
    const {turn,radius}=rotationGrip(box,view,0,54)
    const x=box.x+radius*Math.sin(box.angle+turn),y=box.y-radius*Math.cos(box.angle+turn)
    assert.ok(x>=14-1e-7 && x<=986+1e-7 && y>69 && y<=686+1e-7)
  }
  assert.equal(rotationGrip(full,view,620,50).inset,true)
  assert.equal(rotationGrip({...full,height:400},view,620,50).inset,false)
})
