export function isFileNameTruncated(element: HTMLSpanElement | null) {
  return element !== null && element.scrollWidth > element.clientWidth;
}
