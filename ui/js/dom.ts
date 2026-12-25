/** The element of the console's own document with this id. The document always has it, so a missing one is a bug. */
export function byId<E extends HTMLElement>(id: string, kind: new () => E): E {
  const el = document.getElementById(id);
  if (!(el instanceof kind)) throw new Error(`The document has no ${kind.name} with the id "${id}".`);
  return el;
}

/** The element inside root that a selector names. The same module's markup puts it there, so a missing one is a bug. */
export function find<E extends Element>(root: ParentNode, selector: string, kind: new () => E): E {
  const el = root.querySelector(selector);
  if (!(el instanceof kind)) throw new Error(`Nothing here matches "${selector}".`);
  return el;
}

export function formOf(event: Event) {
  const form = event.currentTarget;
  if (!(form instanceof HTMLFormElement)) throw new Error('This event did not come from a form.');
  return form;
}

export function valueOf(event: Event) {
  const field = event.target;
  return field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement || field instanceof HTMLSelectElement ? field.value : '';
}

export const checkedOf = (event: Event) => event.target instanceof HTMLInputElement && event.target.checked;
