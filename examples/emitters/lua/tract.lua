-- Minimal standard-library-only tract-evidence/0.1 collector; copy into your project.
local M = {}
local path = os.getenv("TRACT_EVIDENCE") or ""
local run = path ~= "" and (tostring(os.time()) .. "-" .. tostring({}):gsub("table: ", "")) or ""
local seq = 0
local function quote(s)
  return '"' .. s:gsub('[%z\1-\31\\"]', function(c)
    local map = { ['\\']='\\\\', ['"']='\\"', ['\n']='\\n', ['\r']='\\r', ['\t']='\\t' }
    return map[c] or string.format('\\u%04x', c:byte())
  end) .. '"'
end
local function json(v)
  local t = type(v)
  if t == "string" then return quote(v) end
  if t == "number" then
    if v ~= v or v == math.huge or v == -math.huge then error("non-finite number in evidence data", 0) end
    local text = string.format("%.14g", v)
    if tonumber(text) ~= v then text = string.format("%.17g", v) end
    return text
  end
  if t == "boolean" then return tostring(v) end
  if t ~= "table" then error("unsupported value in event data: " .. t, 0) end
  local a, n, max, array = {}, 0, 0, true
  for k in pairs(v) do
    n = n + 1
    if type(k) ~= "number" or k < 1 or k % 1 ~= 0 then array = false
    elseif k > max then max = k end
  end
  if array and n > 0 and n == max then
    for i = 1, max do a[i] = json(v[i]) end
    return "[" .. table.concat(a, ",") .. "]"
  end
  for k, x in pairs(v) do
    if type(k) ~= "string" then error("event data keys must be strings", 0) end
    a[#a+1] = quote(k) .. ":" .. json(x)
  end
  return "{" .. table.concat(a, ",") .. "}"
end
local function write(v)
  if path == "" then return end
  local line = json(v)
  local f = assert(io.open(path, "a"))
  local ok, write_err = f:write(line, "\n")
  local closed, close_err = f:close()
  assert(ok and closed, write_err or close_err)
end
local function id() seq = seq + 1; return run .. "-" .. seq end
local function source(level)
  -- Skip C frames (line -1) and this file's own wrappers so src names the caller.
  for i = level + 1, level + 8 do
    local d = debug.getinfo(i, "Sln")
    if not d then break end
    local file = (d.source or ""):gsub("^@", ""):gsub("\\", "/")
    local line = d.currentline or -1
    if file ~= "" and line >= 0 and not file:match("tract%.lua$") then
      local cwd = (os.getenv("PWD") or ""):gsub("\\", "/") .. "/"
      if file:sub(1, #cwd) == cwd then file = file:sub(#cwd + 1) end
      return { file=file, line=line, func=d.name or "" }
    end
  end
  return { file="", line=0, func="" }
end
if path ~= "" then
  local f = io.open(path, "w"); if f then f:close() end
  pcall(write, { type="meta", spec="tract-evidence/0.1", run_id=run, sdk="tract-lua/0.1", ts=os.time() })
end
-- async_scope records a scope that may launch work finishing after the body returns.
-- The close reports the work still outstanding, so a scope that leaves a spawn
-- unfinished is never written as a reliable close.
function M.async_scope(name, body)
  if path == "" then
    return body(function() end, function() return { id="", emit=function() end, finish=function() end } end)
  end
  local root, trace, n = id(), run, 1
  write({ type="event", id=root, trace_id=trace, scope_id=root, seq=n, name=name, kind="scope", src=source(2) })
  local broken, closed, pending = false, false, 0
  local function record(event, data, parent)
    if data ~= nil and (type(data) ~= "table" or #data > 0) then
      broken = true
      error("event data must be a map or nil", 0)
    end
    n = n + 1
    local line = { type="event", id=id(), trace_id=trace, scope_id=root, seq=n, name=event, kind="emit", data=data, src=source(3) }
    if parent then line.parent_id = parent end
    local ok, err = pcall(write, line)
    if not ok then broken = true; error(err, 0) end
  end
  local function emit(event, data)
    if closed then return end
    record(event, data)
  end
  local function spawn(spawn_name)
    if closed then return { id="", emit=function() end, finish=function() end } end
    n = n + 1
    local launch = id()
    local line = { type="event", id=launch, trace_id=trace, scope_id=root, seq=n, name=spawn_name, kind="spawn", src=source(2) }
    local ok, err = pcall(write, line)
    if not ok then broken = true; error(err, 0) end
    pending = pending + 1
    local finished = false
    return {
      id = launch,
      -- Events of the launched work name it as their parent so async_from can follow the link.
      emit = function(event, data) if closed then return end; record(event, data, launch) end,
      finish = function()
        if finished or closed then return end
        finished = true
        pending = pending - 1
      end,
    }
  end
  local result = table.pack(xpcall(function() return body(emit, spawn) end, debug.traceback))
  closed = true
  write({ type="close", trace_id=trace, scope_id=root, complete=(result[1] and not broken and pending == 0) or false, pending_async=pending })
  if not result[1] then error(result[2], 0) end
  return table.unpack(result, 2, result.n)
end

function M.scope(name, body)
  return M.async_scope(name, function(emit) return body(emit) end)
end

return M
