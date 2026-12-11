-- Pandoc filter: mermaid blocks -> TikZ diagram files, md links -> text, heading numbers stripped.
local diagrams = {}
for name in string.gmatch(os.getenv("DIAGRAMS") or "", "[^,]+") do table.insert(diagrams, name) end
local idx = 0

local function esc(s)
  s = s:gsub("\\", "\\textbackslash{}")
  s = s:gsub("([{}_%%#&%$])", "\\%1")
  s = s:gsub("%^", "\\textasciicircum{}")
  s = s:gsub("~", "\\textasciitilde{}")
  return s
end

local function CodeBlock(b)
  if b.classes[1] == "mermaid" then
    idx = idx + 1
    return pandoc.RawBlock("latex", "\\input{diagrams/" .. diagrams[idx] .. "}")
  end
end

local function Header(h)
  h.content = h.content:walk{ Code = function(c) return pandoc.RawInline("latex", "\\texttt{" .. esc(c.text) .. "}") end }
  local first = h.content[1]
  if first and first.t == "Str" and first.text:match("^%d+[%.%d]*%.?$") then
    h.content:remove(1)
    if h.content[1] and h.content[1].t == "Space" then h.content:remove(1) end
    if h.content[1] and h.content[1].t == "Str" and h.content[1].text == "·" then h.content:remove(1) end
    if h.content[1] and h.content[1].t == "Space" then h.content:remove(1) end
  end
  return h
end

local function Code(c)
  return pandoc.RawInline("latex", "\\code{" .. c.text .. "}")
end

local function Link(l)
  local n = l.target:match("^%.?%.?/?0(%d)%-[%w%-]+%.md")
  if n then return pandoc.Str("capítulo " .. n) end
  if l.target:match("%.md") then return l.content end
  if l.target:match("%.yaml$") then return pandoc.Str("apéndice A") end
end

local function Table(t)
  local n = #t.colspecs
  local score = {}
  for i = 1, n do score[i] = 4 end
  local function scan(rows)
    for _, row in ipairs(rows) do
      for i, cell in ipairs(row.cells) do
        if i <= n then
          local len = utf8.len(pandoc.utils.stringify(cell.contents)) or 0
          if len > score[i] then score[i] = len end
        end
      end
    end
  end
  scan(t.head.rows)
  for _, body in ipairs(t.bodies) do scan(body.body) end
  local total = 0
  for i = 1, n do score[i] = math.max(6, math.sqrt(math.min(score[i], 400)) * 3); total = total + score[i] end
  for i = 1, n do t.colspecs[i] = { t.colspecs[i][1], score[i] / total } end
  return t
end
return {{ Table = Table, traverse = "topdown", CodeBlock = CodeBlock, Header = Header, Code = Code, Link = Link }}
