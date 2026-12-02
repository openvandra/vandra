package browser

import (
	"context"
	_ "embed"
	"errors"
)

const maxClipboard = 1 << 20

// The browser's clipboard belongs to its remote viewers, not the Node's
// desktop. Keeping it in the page avoids granting sites access to the
// machine's system clipboard.
//
//go:embed clipboard.js
var clipboard string

func (p *Page) Copy(ctx context.Context) (string, error) {
	var text string
	err := p.Evaluate(ctx, "window.__vandraClipboard.copy()", &text)
	if len(text) > maxClipboard {
		return "", errors.New("browser: clipboard text exceeds 1 MiB")
	}
	return text, err
}

// Paste offers text to the focused editor. Only a confirmed top-document
// focus may update that document's virtual clipboard or receive its event.
func (p *Page) Paste(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(text) > maxClipboard {
		return errors.New("browser: clipboard text exceeds 1 MiB")
	}
	defer p.releaseClipboardObjects(ctx)
	_, target := p.clipboardTarget(ctx)
	if target == "" {
		return p.Insert(ctx, text)
	}
	var result struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	err := p.Call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId": target, "functionDeclaration": pasteClipboard, "arguments": []map[string]any{{"value": text}}, "returnByValue": true,
	}, &result)
	// A stale object belongs to the old document: never retry in the new one.
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if !result.Result.Value {
		return p.Insert(ctx, text)
	}
	return nil
}

// Focus validation and delivery are one task in the authorized isolated world.
const pasteClipboard = `function(value) {
 const doc=this.ownerDocument;
 if(!this.isConnected || !doc.hasFocus())return false;
 let node=this;
 for(let depth=0;depth<32;depth++){
  const root=node.getRootNode();
  if(root.activeElement!==node)return false;
  if(root===doc){
   const data=new DataTransfer();data.setData('text/plain',value);
   const event=new ClipboardEvent('paste',{bubbles:true,composed:true,cancelable:true,clipboardData:data});
   if(this.dispatchEvent(event))doc.execCommand('insertText',false,value);
   return true;
  }
  if(!(root instanceof ShadowRoot))return false;
  node=root.host;
 }
 return false;
}`
