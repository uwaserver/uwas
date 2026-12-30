import { it, expect } from 'vitest';
import { createElement } from 'react';
import { render, screen, fireEvent, act, cleanup } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ConfirmProvider } from './ConfirmModal';
import { useConfirm, type ConfirmContextValue } from './useConfirm';
it('dialog F73890',async()=>{

 let api!: ConfirmContextValue;
 function Harness(){api=useConfirm();return createElement('button', null, 'Background action');}
 const view=render(createElement(ConfirmProvider,{children:createElement(Harness)}));
 let control!:Promise<boolean>;
 act(()=>{control=api.confirmAction({title:'Control'});});
 fireEvent.click(screen.getByRole('button',{name:'Cancel'}));
 expect(await control).toBe(false);


 act(()=>{void api.confirmAction({title:'Focus test'});});
 const dialog=screen.getByRole('dialog');
 screen.getByRole('button',{name:'Confirm'}).focus();
 await userEvent.setup().tab();
 const actual=dialog.contains(document.activeElement);
 if(!actual){expect(actual).toBe(true);}

 view.unmount();cleanup();
});
it('dialog F73891',async()=>{

 let api!: ConfirmContextValue;
 function Harness(){api=useConfirm();return createElement('button', null, 'Background action');}
 const view=render(createElement(ConfirmProvider,{children:createElement(Harness)}));
 let control!:Promise<boolean>;
 act(()=>{control=api.confirmAction({title:'Control'});});
 fireEvent.click(screen.getByRole('button',{name:'Cancel'}));
 expect(await control).toBe(false);


 const outcome:{first:boolean|'pending'}={first:'pending'};
 let first!:Promise<boolean>,second!:Promise<boolean>;
 await act(async()=>{
  first=api.confirmAction({title:'First'});
  void first.then(v=>{outcome.first=v;});
  second=api.confirmAction({title:'Second'});
 });
 expect(screen.getByText('Second')).toBeTruthy();
 fireEvent.click(screen.getByRole('button',{name:'Cancel'}));
 expect(await second).toBe(false);
 await act(async()=>{await Promise.resolve();});
 if(outcome.first!==false){expect(outcome.first).toBe(false);}

 view.unmount();cleanup();
});
it('dialog F73892',async()=>{

 let api!: ConfirmContextValue;
 function Harness(){api=useConfirm();return createElement('button', {onClick:()=>{void api.confirmAction({title:'Opener dialog'});}}, 'Background action');}
 const view=render(createElement(ConfirmProvider,{children:createElement(Harness)}));
 let control!:Promise<boolean>;
 act(()=>{control=api.confirmAction({title:'Control'});});
 fireEvent.click(screen.getByRole('button',{name:'Cancel'}));
 expect(await control).toBe(false);



 const opener=screen.getByRole('button',{name:'Background action'});
 opener.focus();expect(document.activeElement).toBe(opener);
 await userEvent.setup().click(opener);
 expect(screen.getByRole('dialog')).toBeTruthy();
 await userEvent.setup().click(screen.getByRole('button',{name:'Cancel'}));
 const actual=document.activeElement===opener;
 if(!actual){expect(actual).toBe(true);}

 view.unmount();cleanup();
});
