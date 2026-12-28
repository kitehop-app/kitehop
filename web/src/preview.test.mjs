import assert from 'node:assert/strict'
import test from 'node:test'
import {hasFilters,localDate,matchesSearch,historyPath,albumRows,attachmentView,addPage,closePage,decode,extension,format,hexDump,imageMime,markdownLines,table} from './formats.ts'

test('tabs are distinct by file, retain per-file state and select a neighbour on close',()=>{
  const open=id=>({device:'d',id,name:'notes.pdf',size:128})
  const pages=['a','b','c'].reduce((all,id)=>addPage(all,open(id)),[])
  pages[1].mark.page=8
  assert.equal(addPage(pages,open('b')),pages)
  assert.equal(pages[0].mark.page,0)
  assert.equal(closePage(pages,'b','a').pages[0].mark.page,8)
  assert.equal(closePage(pages,'b','a').active,'b')
  assert.equal(closePage(pages,'b','b').active,'c')
  assert.equal(closePage(pages,'c','c').active,'b')
  assert.equal(closePage(pages.slice(0,1),'a','a').active,'')
})

test('read markup and unknown files as inert text or hex',()=>{
  for(const ext of ['html','SVG','xml','js']) assert.equal(format('test.'+ext),'text')
  assert.equal(format('photo.JPEG'),'image')
  assert.equal(format('file.pdf.exe'),'other')
  assert.equal(format('file.tar.gz'),'archive')
  assert.equal(format('example.docm'),'document')
  assert.equal(decode(Uint8Array.of(0xff,0xfe,65,0),false),'A')
  assert.equal(decode(Uint8Array.of(0xfe,0xff,0,65),false),'A')
  assert.equal(decode(new TextEncoder().encode('中文').subarray(0,5),true,true),'中')
  assert.equal(decode(Uint8Array.of(0xd6,0xd0,0xce,0xc4),true),'中文')
  assert.equal(decode(Uint8Array.of(0,1),true),undefined)
  assert.match(hexDump(Uint8Array.of(0,65,255)),/^00000000  00 41 ff +\.A\.$/)
})

test('table preview honours escaped quotes and limits the rendered table',()=>{
  assert.deepEqual(table('x,"a,b"\r\n"one\ntwo","1""2"\n',','),{rows:[['x','a,b'],['one\ntwo','1"2']],truncated:false})
  assert.deepEqual(table('1\t2\t','\t').rows,[['1','2','']])
  assert.equal(table('A\n'.repeat(1000),',').truncated,false)
  for(const s of ['A\n'.repeat(1001),'A,'.repeat(64),'A'.repeat(4097)])assert.equal(table(s,',').truncated,true)
})

test('names without a suffix are not mistaken for binary viewers',()=>{
  for(const name of ['pdf','JPG','mp4','zip','csv','LOG','test.']) {
    assert.equal(extension(name),'')
    assert.equal(format(name),'other')
  }
  for(const name of ['Makefile','DOCKERFILE','.gitignore','.env'])assert.equal(format(name),'text')
  for(const name of ['a.jpe','a.PJPEG','a.JfIf','a.pjp'])assert.equal(imageMime(name),'image/jpeg')
  assert.equal(imageMime('a.CUR'),'image/x-icon')
  assert.deepEqual(markdownLines('# title\r\n\r\nend\nlast'),['# title','','end','last'])
  assert.equal(markdownLines('a\n'.repeat(2100)).length,2001)
})

test('local consecutive photos keep message identity, order and history boundaries',()=>{
  const t=new Date(2026,0,5,9).getTime()
  const source=Array.from({length:7},(_,id)=>({id:String(id),author:'a',time_ms:t+id,file:'lake.jpg'}))
  const files=new Map(source.map(({id})=>[id,{complete:true,size:1048576}]))
  const groups=(rows=source)=>albumRows(rows,files).map(row=>row.map(m=>m.id).join(''))
  assert.deepEqual(groups(),['012','345','6'])
  assert.deepEqual(albumRows(source).map(row=>row.length),Array(7).fill(1))
  const separated=['01','2','345','6']
  for(const change of [{author:'b'},{text:'caption'},{file:'note.pdf'},{author_removed:true},{time_ms:t+300001}]){
    const copy=source.slice()
    copy[2]={...copy[2],...change}
    assert.deepEqual(groups(copy),separated)
  }
  for(const change of [{complete:false},{cleared:true},{size:0},{size:8388609}]){
    files.set('2',{complete:true,size:10,...change})
    assert.deepEqual(groups(),separated)
  }
  files.delete('2')
  assert.deepEqual(groups(),separated)
  assert.ok(albumRows(source,files).flat().every((item,index)=>item===source[index]))
  const midnight=new Date(2026,0,6).getTime()
  assert.deepEqual(groups([{...source[0],time_ms:midnight-1},{...source[1],time_ms:midnight}]),['0','1'])
})

test('captions keep images separate without adding file controls underneath',()=>{
  const photo={id:'b',author:'a',time_ms:1000,file:'image.png',text:'Keep this caption'}
  const local={complete:true,cleared:false,size:2200000}
  const before={...photo,id:'a',text:''}, after={...before,id:'c'}
  const items=[before,photo,after]
  const files=new Map(items.map(m=>[m.id,local]))
  assert.deepEqual(albumRows(items,files),[[before],[photo],[after]])
  assert.deepEqual(items.map(m=>attachmentView(m,local)),['image','image','image'])
  for(const size of [0,undefined,8388609]) assert.equal(attachmentView(photo,{...local,size}),'compact')
  assert.equal(attachmentView(photo,{...local,complete:false}),'details')
  assert.equal(attachmentView(photo,{...local,cleared:true}),'details')
  assert.equal(attachmentView(photo,undefined),'details')
  assert.equal(attachmentView({...photo,file:'note.pdf'},local),'details')
  assert.equal(attachmentView({...before,file:'note.pdf'},local),'compact')
})

test('search combines calendar, type and text without losing file captions',()=>{
  const time_ms=new Date(2026,0,2,0,0,1).getTime()
  const messages=[
    {file:'Book.PDF',text:'Notes',time_ms},
    {file:'pic.JPG',text:'old',time_ms:time_ms-3000},
    {file:'Song.MP3',time_ms},{file:'Clip.MOV',time_ms},
    {text:'HTTPS://example.com/Book',time_ms},{text:'www.example.net',time_ms},
  ]
  const find=(text,kind,date)=>messages.filter(matchesSearch({text,kind,date}))
  assert.equal(localDate(time_ms),'2026-01-02')
  assert.equal(hasFilters({text:'   '}),false)
  assert.equal(hasFilters({text:'',date:'2026-01-02'}),true)
  assert.deepEqual(find(' BOOK '),[messages[0],messages[4]])
  assert.deepEqual(find('notes','files','2026-01-02'),[messages[0]])
  assert.deepEqual(find('','files'),[messages[0]])
  assert.deepEqual(find('','media'),[messages[1],messages[3]])
  assert.deepEqual(find('','media','2026-01-02'),[messages[3]])
  assert.deepEqual(find('','music'),[messages[2]])
  assert.deepEqual(find('','links'),[messages[4]])
})

test('history filters encode literal queries and local day boundaries',()=>{
  const query={text:'  A+ 你 &?  ',kind:'links',date:'2026-03-08'}
  const path=historyPath(query,'cursor')
  assert.match(path,/^history\?/)
  assert.deepEqual(Object.fromEntries(new URLSearchParams(path.split('?')[1])),{
    q:'A+ 你 &?',kind:'link',limit:'20',before:'cursor',
    from:String(new Date(2026,2,8).getTime()),to:String(new Date(2026,2,9).getTime()),
  })
})

test('incomplete and pre-epoch dates never send negative or unbounded history ranges',()=>{
  for(const date of ['0002-03-08','1969-12-31','2026-02-30','bad-date']){
    assert.equal(historyPath({text:'',date}),undefined)
  }
  const url=historyPath({text:'',date:'1970-01-01'})
  const params=new URLSearchParams(url.split('?')[1])
  assert.equal(Number(params.get('from')),Math.max(0,new Date(1970,0,1).getTime()))
  assert.equal(Number(params.get('to')),new Date(1970,0,2).getTime())
  assert.ok(Number(params.get('to'))>0)
})
