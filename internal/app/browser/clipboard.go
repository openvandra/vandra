package browser

import (
	"context"
	_ "embed"
	"encoding/base64"
)

const maxClipboard = 1 << 20

// The browser's clipboard belongs to its remote viewers, not the Node's
// desktop. Keeping it in the page avoids granting sites access to the
// machine's system clipboard.
//
//go:embed clipboard.js
var clipboard string

func (p *Page) lockClipboard(ctx context.Context) error {
	p.clipboardOnce.Do(func() { p.clipboardGate = make(chan struct{}, 1) })
	select {
	case p.clipboardGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			p.unlockClipboard()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Page) unlockClipboard() { <-p.clipboardGate }

// Paste offers a clip to the focused editor. Only a confirmed top-document
// focus may update that document's virtual clipboard or receive its event;
// a focused frame of another process is given its plain text natively.
func (p *Page) Paste(ctx context.Context, clip Clip) error {
	if err := p.lockClipboard(ctx); err != nil {
		return err
	}
	defer p.unlockClipboard()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := clip.check(); err != nil {
		return err
	}
	target, cleanup := p.clipboardTarget(ctx, false)
	defer cleanup()
	if target == nil {
		return nil
	}
	if target.native {
		// Resolve focus again immediately before native insertion. The native command
		// still has the same final focus race as a local keyboard paste.
		check, release := p.clipboardTarget(ctx, false)
		defer release()
		focused := check != nil && check.native && check.backend == target.backend
		if !focused || clip.Text == "" {
			return nil
		}
		return p.Insert(ctx, clip.Text)
	}
	var result struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	err := p.Call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId": target.node, "functionDeclaration": pasteClipboard, "returnByValue": true,
		"arguments": []map[string]any{{"value": clip.Text}, {"value": clip.HTML}, {"value": base64.StdEncoding.EncodeToString(clip.PNG)}},
	}, &result)
	// A stale object belongs to the old document: never retry in the new one.
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	return nil
}

// Focus validation and delivery are one task in the authorized isolated world.
// HTML goes only into an editable element holding the selection, as the
// nodes the Sanitizer API leaves, safe by default, never parsed again as
// markup; elsewhere, or without that API, the plain text goes.
const pasteClipboard = `function(value, html, png) {
 const doc=this.ownerDocument;
 if(!this.isConnected || !doc.hasFocus())return false;
 let node=this;
 for(let depth=0;depth<32;depth++){
  const root=node.getRootNode();
  if(root.activeElement!==node)return false;
  if(root===doc){
   const data=new DataTransfer();
   if(value)data.setData('text/plain',value);
   if(html)data.setData('text/html',html);
   if(png)data.items.add(new File([Uint8Array.from(atob(png),c=>c.charCodeAt(0))],'image.png',{type:'image/png'}));
   const event=new ClipboardEvent('paste',{bubbles:true,composed:true,cancelable:true,clipboardData:data});
   if(!this.dispatchEvent(event))return true;
   const holder=html&&this.isContentEditable&&doc.implementation.createHTMLDocument('').createElement('div');
   const selection=doc.getSelection();
   const range=selection&&selection.rangeCount?selection.getRangeAt(0):null;
   if(holder&&typeof holder.setHTML==='function'&&range&&this.contains(range.commonAncestorContainer)){
    holder.setHTML(html);
    const nodes=doc.createDocumentFragment();
    while(holder.firstChild)nodes.appendChild(doc.adoptNode(holder.firstChild));
    const last=nodes.lastChild;
    range.deleteContents();
    if(last){range.insertNode(nodes);range.setStartAfter(last);range.collapse(true);selection.removeAllRanges();selection.addRange(range)}
    this.dispatchEvent(new InputEvent('input',{bubbles:true,composed:true,inputType:'insertFromPaste'}));
   }else if(value)doc.execCommand('insertText',false,value);
   return true;
  }
  if(!(root instanceof ShadowRoot))return false;
  node=root.host;
 }
 return false;
}`
