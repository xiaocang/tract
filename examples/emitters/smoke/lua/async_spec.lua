-- Spawn, parent_id and outstanding-work accounting for the Lua collector.
-- Records are newline-delimited JSON with no fixed key order, so these checks
-- look for the field fragments they need instead of decoding whole records.
local function evidence_path()
  local path = os.getenv("TRACT_EVIDENCE")
  assert.is_truthy(path, "TRACT_EVIDENCE is not set")
  return path
end

local function records_matching(fragment)
  local found = {}
  for line in io.lines(evidence_path()) do
    if line:find(fragment, 1, true) then found[#found + 1] = line end
  end
  return found
end

local function one_record(fragment)
  local found = records_matching(fragment)
  assert.are.equal(1, #found, "expected one record matching " .. fragment .. ", got " .. #found)
  return found[1]
end

local function scope_root_id(name)
  for _, line in ipairs(records_matching('"kind":"scope"')) do
    if line:find('"name":"' .. name .. '"', 1, true) then
      return line:match('"id":"([^"]+)"')
    end
  end
  error("no scope root named " .. name)
end

describe("tract async collector", function()
  it("links a spawn to its work and closes reliably when the work finishes", function()
    local tract = require("tract")
    local launch
    tract.async_scope("async.finished", function(emit, spawn)
      emit("async.request", { ok = true })
      launch = spawn("async.work")
      assert.is_truthy(launch.id)
      launch.emit("async.work.done", { ok = true })
      launch.finish()
    end)

    local root = scope_root_id("async.finished")
    local spawn_line = one_record('"kind":"spawn"')
    assert.is_truthy(spawn_line:find('"id":"' .. launch.id .. '"', 1, true))
    local target = one_record('"name":"async.work.done"')
    assert.is_truthy(target:find('"parent_id":"' .. launch.id .. '"', 1, true))
    local close = one_record('"type":"close"')
    assert.is_truthy(close:find('"scope_id":"' .. root .. '"', 1, true))
    assert.is_truthy(close:find('"complete":true', 1, true))
    assert.is_truthy(close:find('"pending_async":0', 1, true))
  end)

  it("does not report a reliable close while work is outstanding", function()
    local tract = require("tract")
    tract.async_scope("async.orphan", function(_, spawn)
      local work = spawn("async.work")
      work.emit("async.work.done", { ok = true })
      -- no finish(): the work is still outstanding when the scope ends
    end)

    local root = scope_root_id("async.orphan")
    for _, line in ipairs(records_matching('"type":"close"')) do
      if line:find('"scope_id":"' .. root .. '"', 1, true) then
        assert.is_truthy(line:find('"complete":false', 1, true))
        assert.is_truthy(line:find('"pending_async":1', 1, true))
        return
      end
    end
    error("no close record for async.orphan")
  end)

  it("accepts a late finish without writing after the close", function()
    local tract = require("tract")
    local work
    tract.async_scope("async.late-finish", function(_, spawn)
      work = spawn("async.work")
    end)
    local function count()
      local n = 0
      for _ in io.lines(evidence_path()) do n = n + 1 end
      return n
    end
    local before = count()

    work.finish()
    work.finish()

    assert.are.equal(before, count())
  end)
  it("marks a caught spawn write failure incomplete", function()
    local tract = require("tract")
    tract.async_scope("async.spawn.failure", function(_, spawn)
      assert.is_false(pcall(spawn, function() end))
    end)
    local root = scope_root_id("async.spawn.failure")
    for _, line in ipairs(records_matching('"type":"close"')) do
      if line:find('"scope_id":"' .. root .. '"', 1, true) then
        assert.is_truthy(line:find('"complete":false', 1, true))
        assert.is_truthy(line:find('"pending_async":0', 1, true))
        return
      end
    end
    error("no close record for async.spawn.failure")
  end)
end)
