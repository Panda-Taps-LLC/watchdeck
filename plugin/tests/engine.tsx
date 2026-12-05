// A row of the band that is not the mod's, standing in for whatever else
// draws above the prompt. The band is one row per plugin: the mod draws its
// own row or passes with `next(e)`, and this row is there either way, so a
// test tells "the mod drew nothing" by the mod's own text and keys being
// absent while this row is present.

import type { On } from 'claude-code'

export function engineBand(on: On): void {
  on('ui.render', { component: 'AbovePrompt' }, ($, e) => {
    const { Text } = $.ui.resolve(e)
    return <Text>engine band</Text>
  })
}
