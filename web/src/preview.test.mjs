import assert from 'node:assert/strict'
import test from 'node:test'
import {addPage,closePage,decode,extension,format,hexDump,imageMime,markdownLines,table} from './formats.ts'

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
