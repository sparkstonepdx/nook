/** Saves what's typed, and clears it only once it's saved and nothing else has been typed since. */
export async function saveTyped(typed: () => string, save: () => Promise<boolean>, clear: () => void) {
  const sent = typed();
  if ((await save()) && typed() === sent) clear();
}
