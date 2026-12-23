import { createElement, lazy, useEffect, useState, type ComponentType, type LazyExoticComponent } from "react";

/**
 * A window whose code comes when it is first opened. A chunk that does not come (the panel was updated under this tab, or
 * the network) leaves the admin as it is: the window reports itself gone (`onGone` closes it), and the next opening asks
 * for the chunk again.
 */
export function lazyWindow<P extends object>(load: () => Promise<ComponentType<P>>) {
  type Props = P & { onGone: () => void };
  const make = (): LazyExoticComponent<ComponentType<Props>> =>
    lazy(() =>
      load().then(
        (Chunk) => ({ default: Chunk as ComponentType<Props> }),
        () => {
          function Gone({ onGone }: Props) {
            // renewed only now that this one is on screen: renewed earlier, React's own retry would pick the new one up and ask for ever
            useEffect(() => {
              current = make();
              onGone();
            }, [onGone]);
            return <></>;
          }
          return { default: Gone as ComponentType<Props> };
        },
      ),
    );
  let current = make();
  return function LazyWindow(props: Props) {
    const [Chunk] = useState(() => current);
    return createElement(Chunk as ComponentType<Props>, props);
  };
}
