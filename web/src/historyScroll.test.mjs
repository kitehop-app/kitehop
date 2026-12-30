import assert from 'node:assert/strict'
import test from 'node:test'
import {Virtualizer} from '@tanstack/react-virtual'
import {anchorHistoryResize} from './historyScroll.ts'

function history(offset=2000) {
  const list=new Virtualizer({
    count:28, estimateSize:()=>98, initialOffset:offset, initialRect:{width:800,height:480},
    getScrollElement:()=>null, scrollToFn:()=>{}, anchorTo:'end', scrollEndThreshold:90, overscan:6
  })
  list.shouldAdjustScrollPositionOnItemSizeChange=anchorHistoryResize
  list.getVirtualItems()
  list.scrollDirection='backward'
  return list
}

test('mounting, decoding and remounting a photo above the viewport preserve wheel progress',()=>{
  const list=history()
  const position=()=>list.getVirtualItems().find(row=>row.index===20).start-list.scrollOffset
  const start=position()
  // Placeholder, empty image, decoded portrait. The top of the visible row
  // must only move by the user input, including while scrolling backwards.
  for(const height of [182,70,286]) {
    list.resizeItem(14,height)
    assert.equal(position(),start)
  }
  list.scrollOffset-=72
  for(const height of [182,70,286]) {
    list.resizeItem(14,height)
    assert.equal(position(),start+72)
  }
})

test('resizing a visible or later row leaves the reading position alone',()=>{
  const list=history()
  list.resizeItem(20,286)
  list.resizeItem(21,70)
  assert.equal(list.scrollOffset,2000)
})

test('the virtualizer still follows a growing photo at the bottom',()=>{
  const list=history(28*98-480)
  list.resizeItem(27,286)
  assert.equal(list.scrollOffset,list.getTotalSize()-480)
})

test('same-frame measurements account for earlier changes before classifying the next row',()=>{
  const growing=history()
  growing.resizeItem(14,286)
  growing.resizeItem(21,286)
  assert.equal(growing.scrollOffset,2000+188)

  const shrinking=history()
  for(let i=14;i<=19;i++) shrinking.resizeItem(i,48)
  assert.equal(shrinking.scrollOffset,2000-6*50)
})

test('a hidden first row regaining its height does not push the reader off the top',()=>{
  const list=history(0)
  list.resizeItem(0,0)
  list.getVirtualItems()
  list.resizeItem(0,182)
  assert.equal(list.scrollOffset,0)
})
