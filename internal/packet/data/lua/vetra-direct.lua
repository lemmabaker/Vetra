-- Only called by Vetra Direct for an outbound ClientHello/QUIC Initial on
-- the built-in host list. No packet change, no content or hostname output.
local pipe = io.stdout
function vetra_direct(_, desync)
    local ip = desync.target and desync.target.ip
    if not desync.outgoing or type(ip) ~= "string" or #ip ~= 4 then return end
    if desync.replay and desync.replay_piece and desync.replay_piece > 1 then return end
    pipe:write("VETRA4 " .. ntop(ip) .. "\n")
    pipe:flush()
end
